package server

// These tests run the real server against the fake VM and check the
// promises a user would notice being broken: who can touch which box, who
// can sign in, who can open which app, and what a box is allowed to see.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"

	"github.com/slashtechno/pouch/internal/api"
	"github.com/slashtechno/pouch/internal/client"
	"github.com/slashtechno/pouch/internal/store"
	"github.com/slashtechno/pouch/internal/vm"
)

// A server with two addresses keeps each visitor on the one they came to,
// and believes no address it was not told about.
func TestTwoAddresses(t *testing.T) {
	t.Setenv("POUCH_URL", "https://pouch.home.test, https://Pouch.test/")
	t.Setenv("POUCH_DATA", t.TempDir())
	t.Setenv("POUCH_VM", "fake")
	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.store.Close()

	for host, want := range map[string]string{
		"pouch.home.test": "https://pouch.home.test/activate",
		"pouch.test":      "https://pouch.test/activate",
		"evil.test":       "https://pouch.home.test/activate",
	} {
		r := httptest.NewRequest("POST", "/api/login/start", strings.NewReader("{}"))
		r.Host = host
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("signing in at %s: got %s, want a link to %s", host, w.Body, want)
		}
	}

	t.Setenv("POUCH_URL", "https://pouch.home.test,http://pouch.test")
	if _, err := ConfigFromEnv(); err == nil {
		t.Error("https and http addresses were accepted together")
	}
}

// Switching between virtual machines and containers must not lose track of
// the disks of boxes that are already there.
func TestSwitchingWaitsForOldBoxes(t *testing.T) {
	ts := newTestServer(t)
	_, alice := ts.signIn("alice", api.Member)
	if err := alice.NewBox(t.Context(), "shop"); err != nil {
		t.Fatal(err)
	}
	other := ts.cfg
	other.VM = "podman"
	refusal := "change it back"
	if _, err := New(other); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Errorf("switching with a box present: %v", err)
	}
	if err := alice.DeleteBox(t.Context(), "shop"); err != nil {
		t.Fatal(err)
	}
	// Podman itself is missing here, so this fails too, but later.
	if _, err := New(other); err == nil || strings.Contains(err.Error(), refusal) {
		t.Errorf("switching with no boxes left: %v", err)
	}
}

type testServer struct {
	*Server
	http *httptest.Server
	t    *testing.T
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	s, err := New(Config{
		DataDir: t.TempDir(), URL: "http://pouch.test", AppDomain: "pouch.test",
		VM: "fake", BoxImage: "localhost:1/pouch-box", BoxCPUs: 1, BoxMemoryGB: 1, BoxDiskGB: 8, MaxBoxes: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	t.Cleanup(func() {
		ts.Close()
		s.store.Close()
	})
	return &testServer{Server: s, http: ts, t: t}
}

// signIn creates a user and returns them with an API client of their own.
func (ts *testServer) signIn(name, role string) (store.User, *client.Client) {
	ts.t.Helper()
	u, err := ts.store.CreateUser(name, role)
	if err != nil {
		ts.t.Fatal(err)
	}
	secret, err := issue(ts.store, u.ID, kindToken, "test", "", 0)
	if err != nil {
		ts.t.Fatal(err)
	}
	return u, &client.Client{Server: ts.http.URL, Token: secret}
}

// get requests a path on a hostname the way a browser behind the proxy
// would, without following redirects.
func (ts *testServer) get(host, path string, headers map[string]string) *http.Response {
	ts.t.Helper()
	req, _ := http.NewRequest("GET", ts.http.URL+path, nil)
	req.Host = host
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	noRedirects := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirects.Do(req)
	if err != nil {
		ts.t.Fatal(err)
	}
	ts.t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// appCookieFor signs a user in to one app hostname, as the browser
// hand-off would.
func (ts *testServer) appCookieFor(u store.User, hostname string) string {
	ts.t.Helper()
	secret, err := issue(ts.store, u.ID, kindApp, "", hostname, sessionLife)
	if err != nil {
		ts.t.Fatal(err)
	}
	return appCookie + "=" + secret
}

func TestBoxesBelongToTheirOwner(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	_, alice := ts.signIn("alice", api.Member)
	_, bob := ts.signIn("bob", api.Member)
	_, admin := ts.signIn("root", api.Admin)

	if err := alice.NewBox(ctx, "shop"); err != nil {
		t.Fatal(err)
	}

	if _, err := bob.Box(ctx, "shop"); err == nil {
		t.Error("bob can see alice's box")
	}
	if err := bob.DeleteBox(ctx, "shop"); err == nil {
		t.Error("bob can delete alice's box")
	}
	if err := bob.BoxAction(ctx, "shop", "stop"); err == nil {
		t.Error("bob can stop alice's box")
	}
	if boxes, _ := bob.Boxes(ctx); len(boxes) != 0 {
		t.Errorf("bob's list shows %d boxes, want 0", len(boxes))
	}
	if err := bob.NewBox(ctx, "shop"); err == nil {
		t.Error("bob could reuse the name of alice's box")
	}
	if _, err := admin.Box(ctx, "shop"); err != nil {
		t.Errorf("an admin cannot see alice's box: %v", err)
	}

	// MaxBoxes is 2 in these tests.
	if err := alice.NewBox(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	if err := alice.NewBox(ctx, "third"); err == nil {
		t.Error("alice went over the box limit")
	}
}

// browser is an HTTP client that keeps cookies and does not follow
// redirects, so a test can look at each answer.
func (ts *testServer) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// post submits a form and returns the status code.
func (ts *testServer) post(browser *http.Client, path string, form url.Values) int {
	ts.t.Helper()
	resp, err := browser.PostForm(ts.http.URL+path, form)
	if err != nil {
		ts.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestSigningIn(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	_, admin := ts.signIn("root", api.Admin)
	_, member := ts.signIn("mallory", api.Member)

	// An admin adds alice, who chooses a password through the invite link.
	invite, err := admin.NewUser(ctx, "alice", api.Member)
	if err != nil {
		t.Fatal(err)
	}
	code := invite.URL[strings.Index(invite.URL, "code=")+len("code="):]
	browser := ts.browser()
	if status := ts.post(browser, "/invite", url.Values{"code": {code}, "password": {"short"}}); status != http.StatusUnprocessableEntity {
		t.Errorf("a five-letter password got %d, want 422", status)
	}
	if status := ts.post(browser, "/invite", url.Values{"code": {code}, "password": {"correct horse"}}); status != http.StatusSeeOther {
		t.Fatalf("accepting the invite got %d, want a redirect", status)
	}
	if status := ts.post(ts.browser(), "/invite", url.Values{"code": {code}, "password": {"another password"}}); status != http.StatusUnauthorized {
		t.Errorf("the same invite worked twice (%d)", status)
	}

	// The password signs a fresh browser in; a wrong one does not.
	if status := ts.post(ts.browser(), "/login", url.Values{"name": {"alice"}, "password": {"wrong horse"}}); status != http.StatusUnauthorized {
		t.Errorf("a wrong password got %d, want 401", status)
	}
	if status := ts.post(ts.browser(), "/login", url.Values{"name": {"alice"}, "password": {"correct horse"}}); status != http.StatusSeeOther {
		t.Errorf("the right password got %d, want a redirect", status)
	}

	// "pouch login": a computer gets its token only after the code it
	// shows has been approved in a signed-in browser.
	computer := &client.Client{Server: ts.http.URL}
	start, err := computer.LoginStart(ctx, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if finish, err := computer.LoginFinish(ctx, start.Secret); err != nil || finish.Approved {
		t.Errorf("a login nobody approved finished: %+v, %v", finish, err)
	}
	if status := ts.post(ts.browser(), "/activate", url.Values{"code": {start.Code}}); status == http.StatusOK {
		t.Error("a browser that is not signed in approved a login")
	}
	if status := ts.post(browser, "/activate", url.Values{"code": {start.Code}}); status != http.StatusOK {
		t.Fatalf("approving the code got %d", status)
	}
	finish, err := computer.LoginFinish(ctx, start.Secret)
	if err != nil || !finish.Approved {
		t.Fatalf("the approved login did not finish: %+v, %v", finish, err)
	}
	if _, err := computer.LoginFinish(ctx, start.Secret); err == nil {
		t.Error("one approval handed out two tokens")
	}
	alice := &client.Client{Server: ts.http.URL, Token: finish.Token}
	if me, err := alice.Me(ctx); err != nil || me.User.Name != "alice" || me.VM != "fake" {
		t.Errorf("the token signs in as %q (%v), want alice", me.User.Name, err)
	}

	// Signing out revokes the token.
	if err := alice.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := alice.Me(ctx); err == nil {
		t.Error("a token still works after logout")
	}

	// An admin's reset signs a user out everywhere and ends their password.
	_, bobClient := ts.signIn("bob", api.Member)
	if _, err := bobClient.Me(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ResetUser(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := bobClient.Me(ctx); err == nil {
		t.Error("a token still works after the user was reset")
	}
	if status := ts.post(ts.browser(), "/login", url.Values{"name": {"alice"}, "password": {"correct horse"}}); status != http.StatusSeeOther {
		t.Errorf("resetting bob changed alice's sign-in (%d)", status)
	}
	if _, err := admin.ResetUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if status := ts.post(ts.browser(), "/login", url.Values{"name": {"alice"}, "password": {"correct horse"}}); status != http.StatusUnauthorized {
		t.Errorf("the old password got %d after a reset, want 401", status)
	}

	// Members cannot add people or reset an admin's password.
	if _, err := member.NewUser(ctx, "eve", api.Member); err == nil {
		t.Error("a member could add a user")
	}
	if _, err := member.ResetUser(ctx, "root"); err == nil {
		t.Error("a member could make an invite link for an admin")
	}
}

func TestTooManyWrongPasswords(t *testing.T) {
	ts := newTestServer(t)
	u, _ := ts.signIn("alice", api.Member)
	if err := ts.setPassword(u, "correct horse"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < wrongPasswordLimit; i++ {
		ts.post(ts.browser(), "/login", url.Values{"name": {"alice"}, "password": {"guess"}})
	}
	if status := ts.post(ts.browser(), "/login", url.Values{"name": {"alice"}, "password": {"correct horse"}}); status != http.StatusUnauthorized {
		t.Errorf("after %d wrong passwords the right one got %d, want a refusal for a while", wrongPasswordLimit, status)
	}
}

func TestAppVisibility(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	alice, aliceClient := ts.signIn("alice", api.Member)
	bob, _ := ts.signIn("bob", api.Member)
	root, _ := ts.signIn("root", api.Admin)

	// The "app in the box" reports what reached it.
	var gotCookie, gotUser, gotToken string
	box := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie, gotUser, gotToken = r.Header.Get("Cookie"), r.Header.Get("X-Pouch-User"), r.Header.Get("Authorization")
		w.Write([]byte("hello from the box"))
	}))
	defer box.Close()
	ts.testDial = func(ctx context.Context, boxName string, port int) (net.Conn, error) {
		return net.Dial("tcp", box.Listener.Addr().String())
	}

	if err := aliceClient.NewBox(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	const host = "shop.pouch.test"
	expose := func(visibility string) {
		t.Helper()
		_, err := aliceClient.Expose(ctx, host, api.ExposeRequest{Box: "shop", Port: 3000, Visibility: visibility})
		if err != nil {
			t.Fatal(err)
		}
	}

	expose(api.Private)
	if resp := ts.get(host, "/", nil); resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "http://pouch.test/auth/app?") {
		t.Errorf("a stranger got %d from a private app, want a redirect to sign in", resp.StatusCode)
	}
	if resp := ts.get(host, "/", map[string]string{"Cookie": ts.appCookieFor(bob, host)}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("another member got %d from a private app, want 403", resp.StatusCode)
	}
	if resp := ts.get(host, "/", map[string]string{"Cookie": ts.appCookieFor(root, host)}); resp.StatusCode != http.StatusOK {
		t.Errorf("an admin got %d from a member's private app, want 200", resp.StatusCode)
	}
	// A cookie issued for one hostname must not open another.
	if resp := ts.get(host, "/", map[string]string{"Cookie": ts.appCookieFor(alice, "other.pouch.test")}); resp.StatusCode != http.StatusFound {
		t.Errorf("a cookie for another hostname got %d, want a redirect to sign in", resp.StatusCode)
	}

	resp := ts.get(host, "/", map[string]string{
		"Cookie":       ts.appCookieFor(alice, host) + `; theme=dark; prefs={"a":"b"}`,
		"X-Pouch-User": "root",
		// A pouch command pointed at the app's address by mistake.
		"Authorization": "Bearer pouch_token_secret",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the owner got %d from her own app", resp.StatusCode)
	}
	if strings.Contains(gotCookie, appCookie) {
		t.Errorf("the box received pouch's cookie: %q", gotCookie)
	}
	if gotToken != "" {
		t.Errorf("the box received a pouch token: %q", gotToken)
	}
	if gotCookie != `theme=dark; prefs={"a":"b"}` {
		t.Errorf("the box got the cookies %q, want exactly the app's own", gotCookie)
	}
	if gotUser != "alice" {
		t.Errorf("the box was told the visitor is %q, want alice", gotUser)
	}

	// A page on another address must not be able to use her sign-in.
	resp = ts.get(host, "/", map[string]string{"Cookie": ts.appCookieFor(alice, host), "Origin": "http://evil.pouch.test"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a request sent by another site got %d from a private app, want 403", resp.StatusCode)
	}

	expose(api.Public)
	if resp := ts.get(host, "/", map[string]string{"X-Pouch-User": "root"}); resp.StatusCode != http.StatusOK {
		t.Errorf("a stranger got %d from a public app, want 200", resp.StatusCode)
	}
	if gotUser != "" {
		t.Errorf("a stranger could claim to be %q", gotUser)
	}
}

func TestStoppedBoxes(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	_, alice := ts.signIn("alice", api.Member)
	if err := alice.NewBox(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	const host = "shop.pouch.test"
	if _, err := alice.Expose(ctx, host, api.ExposeRequest{Box: "shop", Port: 3000, Visibility: api.Public}); err != nil {
		t.Fatal(err)
	}
	if err := alice.BoxAction(ctx, "shop", api.Stop); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		t.Helper()
		b, err := alice.Box(ctx, "shop")
		if err != nil {
			t.Fatal(err)
		}
		return b.Status
	}

	// A visitor to its app must not start a box its owner stopped.
	if resp := ts.get(host, "/", nil); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("a visitor to a stopped box's app got %d, want 502", resp.StatusCode)
	}
	if status() != api.BoxStopped {
		t.Errorf("a visitor to its app left the box %s, want it still stopped", status())
	}

	// Its owner connecting over SSH does. (The connection itself fails
	// here: a pretend box has nothing to connect to.)
	if conn, err := alice.Tunnel(ctx, "shop"); err == nil {
		conn.Close()
	}
	if status() != api.BoxRunning {
		t.Errorf("connecting over SSH left the box %s, want it running", status())
	}
}

func TestBackupRestoreAndCopy(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	_, alice := ts.signIn("alice", api.Member)
	if err := alice.NewBox(ctx, "shop"); err != nil {
		t.Fatal(err)
	}

	var backup bytes.Buffer
	if err := alice.Backup(ctx, "shop", &backup); err != nil || backup.Len() == 0 {
		t.Fatalf("alice could not back up her box: %v (%d bytes)", err, backup.Len())
	}
	if err := alice.Restore(ctx, "shop2", bytes.NewReader(backup.Bytes())); err != nil {
		t.Errorf("alice could not restore her backup: %v", err)
	}
	if err := alice.DeleteBox(ctx, "shop2"); err != nil {
		t.Fatal(err)
	}
	if err := alice.CopyBox(ctx, "shop", "shop2"); err != nil {
		t.Errorf("alice could not copy her box: %v", err)
	}
	if err := alice.DeleteBox(ctx, "shop2"); err != nil {
		t.Fatal(err)
	}

	// A refusal part-way through an upload still has to say why.
	ts.cfg.BoxDiskGB = 0
	if err := alice.Restore(ctx, "shop2", bytes.NewReader(backup.Bytes())); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("a backup larger than a box gave %v", err)
	}
}

func TestHostnameRules(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	_, alice := ts.signIn("alice", api.Member)
	_, bob := ts.signIn("bob", api.Member)
	_, admin := ts.signIn("root", api.Admin)
	alice.NewBox(ctx, "shop")
	bob.NewBox(ctx, "blog")
	admin.NewBox(ctx, "site")

	expose := func(c *client.Client, hostname, box string) error {
		_, err := c.Expose(ctx, hostname, api.ExposeRequest{Box: box, Port: 80, Visibility: api.Public})
		return err
	}

	for _, allowed := range []string{"blog.pouch.test", "blog-api.pouch.test"} {
		if err := expose(bob, allowed, "blog"); err != nil {
			t.Errorf("bob could not use %s: %v", allowed, err)
		}
	}
	for _, refused := range []string{
		"shop.pouch.test",      // the address alice's box gets by default
		"pouch.test",           // the server itself
		"anything.pouch.test",  // not named after his box
		"blog.evil.pouch.test", // more than one part where the name goes
		"blog-x.shop.pouch.test",
		"bobs-blog.example.org", // a domain of his own: admins only
		"not a hostname",
	} {
		if err := expose(bob, refused, "blog"); err == nil {
			t.Errorf("bob was allowed to use %q", refused)
		}
	}
	if err := expose(admin, "site.example.org", "site"); err != nil {
		t.Errorf("an admin could not use a domain of their own: %v", err)
	}
	if err := expose(bob, "blog.pouch.test", "shop"); err == nil {
		t.Error("bob exposed a box he does not own")
	}
}

// Without a server, the pouch command runs this same code for itself. Only
// that one command may use it.
func TestLocalModeAcceptsOnlyItsOwnToken(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("POUCH_VM", "fake")
	address, token, stop, err := StartLocal()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	ctx := context.Background()

	owner := &client.Client{Server: address, Token: token}
	if err := owner.NewBox(ctx, "shop"); err != nil {
		t.Fatalf("the command could not make a box on its own computer: %v", err)
	}
	for _, wrong := range []string{"", "guess"} {
		other := &client.Client{Server: address, Token: wrong}
		if _, err := other.Boxes(ctx); err == nil {
			t.Errorf("another program got in with the token %q", wrong)
		}
	}
}

// brokenDownload is a VM whose image download fails the first time, as when
// the network drops out half-way.
type brokenDownload struct {
	vm.VM
	failed bool
}

func (b *brokenDownload) DownloadImage(ctx context.Context, image string) error {
	if !b.failed {
		b.failed = true
		return errors.New("the network went away")
	}
	return b.VM.DownloadImage(ctx, image)
}

func TestFailedImageDownloadIsTriedAgain(t *testing.T) {
	ts := newTestServer(t)
	ts.vm = &brokenDownload{VM: vm.NewFake()}
	_, c := ts.signIn("ada", api.Member)
	ctx := context.Background()

	if err := c.NewBox(ctx, "shop"); err == nil || !strings.Contains(err.Error(), "network") {
		t.Fatalf("a failed download said %v, want the reason", err)
	}
	if err := c.NewBox(ctx, "shop"); err != nil {
		t.Fatalf("asking again: %v", err)
	}
}

// outdated is a VM whose image is an old version, and which cannot download.
type outdated struct{ vm.VM }

func (outdated) HasImage(ctx context.Context, image, digest string) (bool, error) {
	return digest == "", nil
}

func (outdated) DownloadImage(ctx context.Context, image string) error {
	return errors.New("the network went away")
}

// Once an image is here, no trouble with the network may keep people from
// making boxes.
func TestNewBoxesWithoutTheNetwork(t *testing.T) {
	ts := newTestServer(t)
	ts.vm = &outdated{VM: vm.NewFake()}
	_, c := ts.signIn("ada", api.Member)
	if err := c.NewBox(t.Context(), "offline"); err != nil {
		t.Errorf("with a registry that cannot be reached: %v", err)
	}

	images := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer images.Close()
	ts.cfg.BoxImage = strings.TrimPrefix(images.URL, "http://") + "/pouch-box"
	if err := crane.Push(empty.Image, ts.cfg.BoxImage); err != nil {
		t.Fatal(err)
	}
	if ready, _ := ts.hasNewestImage(t.Context()); ready {
		t.Error("the newer image in the registry was not noticed")
	}
	if err := c.NewBox(t.Context(), "cut-off"); err != nil {
		t.Errorf("with a download that fails: %v", err)
	}
}

// Restoring an old copy of the database leaves machines it knows nothing
// about, and they may hold somebody's work.
func TestUnknownMachineIsLeftAlone(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	_, alice := ts.signIn("alice", api.Member)
	if err := ts.vm.Create(ctx, vm.Spec{Name: "lost"}, ts.cfg.BoxImage); err != nil {
		t.Fatal(err)
	}
	if err := alice.NewBox(ctx, "lost"); err == nil {
		t.Error("a box was made over a machine pouch has no record of")
	}
	machines, err := ts.vm.Running(ctx)
	if _, exists := machines["lost"]; err != nil || !exists {
		t.Errorf("the machine is gone (%v)", err)
	}
}
