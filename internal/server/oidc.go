package server

// Signing in through an OpenID Connect provider (Pocket ID, Authentik,
// Keycloak and the like), instead of with a password kept by pouch.
//
// It is switched on by the three POUCH_OIDC_ settings. Then the sign-in
// page has one button, which goes: /oidc/start -> the provider's own
// sign-in page -> /oidc/callback. The provider says who the person is, and
// the session that follows is the same as after a password.
//
// Who may use the server is still decided here: the person's username at
// the provider has to be a pouch user already ("pouch user add"). That
// makes the username the whole identity, so the provider must not let
// people choose or change their own.

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/slashtechno/pouch/internal/api"
)

// oidcCookie remembers, during the trip to the provider and back, the two
// random values that prove the answer belongs to the question.
const oidcCookie = "pouch_oidc"

func (s *Server) usesOIDC() bool { return s.cfg.OIDCIssuer != "" }

// oidcSetup asks the provider where its pages are. It asks each time
// someone signs in, which is rare, so that pouch can start while the
// provider is down and needs nothing refreshed.
func (s *Server) oidcSetup(ctx context.Context) (*oidc.Provider, oauth2.Config, error) {
	provider, err := oidc.NewProvider(ctx, s.cfg.OIDCIssuer)
	if err != nil {
		return nil, oauth2.Config{}, err
	}
	return provider, oauth2.Config{
		ClientID:     s.cfg.OIDCClientID,
		ClientSecret: s.cfg.OIDCClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  s.cfg.URL + "/oidc/callback",
		Scopes:       []string{oidc.ScopeOpenID, "profile"},
	}, nil
}

// oidcNotWorking answers when the provider could not be set up, and
// leaves the reason in the log for whoever runs the server.
func (s *Server) oidcNotWorking(w http.ResponseWriter, err error) {
	log.Printf("sign-in through %s failed: %v", s.cfg.OIDCIssuer, err)
	s.renderMessage(w, http.StatusBadGateway, "Signing in through the provider is not working",
		"Whoever runs this server should check POUCH_OIDC_ISSUER. The provider's answer: "+err.Error())
}

// pageOIDCStart sends the browser to the provider to sign in.
func (s *Server) pageOIDCStart(w http.ResponseWriter, r *http.Request) {
	_, config, err := s.oidcSetup(r.Context())
	if err != nil {
		s.oidcNotWorking(w, err)
		return
	}
	state := randomHex()
	// The verifier is a secret only this browser holds (PKCE). The
	// provider gets its hash now and the secret itself at the end, so a
	// stolen answer is no use to anyone else.
	verifier := oauth2.GenerateVerifier()
	s.setCookie(w, oidcCookie, state+" "+verifier, 10*time.Minute)
	http.Redirect(w, r, config.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), http.StatusSeeOther)
}

// pageOIDCCallback is where the provider sends the browser back.
func (s *Server) pageOIDCCallback(w http.ResponseWriter, r *http.Request) {
	const tryAgain = "Go back and sign in again."
	cookie, err := r.Cookie(s.cookieName(oidcCookie))
	s.clearCookie(w, oidcCookie)
	if err != nil {
		s.renderMessage(w, http.StatusBadRequest, "That sign-in took too long", tryAgain)
		return
	}
	state, verifier, _ := strings.Cut(cookie.Value, " ")
	if state == "" || verifier == "" || r.URL.Query().Get("state") != state {
		s.renderMessage(w, http.StatusBadRequest, "That sign-in did not start here", tryAgain)
		return
	}

	provider, config, err := s.oidcSetup(r.Context())
	if err != nil {
		s.oidcNotWorking(w, err)
		return
	}
	// Swap the one-time code in the address for the provider's signed
	// statement of who this is (the "ID token"), and check its signature.
	token, err := config.Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		log.Printf("sign-in through %s was refused: %v", s.cfg.OIDCIssuer, err)
		s.renderMessage(w, http.StatusUnauthorized, "The identity provider refused",
			"Whoever runs this server should check POUCH_OIDC_CLIENT_ID and POUCH_OIDC_CLIENT_SECRET. The provider's answer: "+err.Error())
		return
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	idToken, err := provider.Verifier(&oidc.Config{ClientID: config.ClientID}).Verify(r.Context(), rawIDToken)
	if err != nil {
		s.renderMessage(w, http.StatusUnauthorized, "The identity provider's answer could not be trusted", err.Error())
		return
	}
	var claims struct {
		Username string `json:"preferred_username"`
	}
	if err := idToken.Claims(&claims); err != nil || claims.Username == "" {
		s.renderMessage(w, http.StatusUnauthorized, "The identity provider did not say who you are",
			"pouch needs the username (the preferred_username claim, part of the profile scope).")
		return
	}

	// Taken exactly as given. Folding "Alice" to "alice" would let two
	// different people at the provider be the same pouch user.
	name := claims.Username
	if !api.ValidName(name) {
		s.renderMessage(w, http.StatusForbidden, "Your username does not work with pouch",
			"You signed in as "+claims.Username+". pouch usernames are "+api.NameRule+".")
		return
	}
	u, err := s.store.UserByName(name)
	if err != nil {
		s.renderMessage(w, http.StatusForbidden, "You are not a user of this pouch server",
			"You signed in as "+name+". Whoever runs this server can add you with: pouch user add "+name)
		return
	}
	if err := s.startSession(w, u); err != nil {
		s.serverError(w, err)
		return
	}
	s.afterSignIn(w, r)
}
