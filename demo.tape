# The demo in the README. Record it again with: vhs demo.tape
#
# It makes and deletes boxes named shop and shop2, so run it where you have
# neither. The first box on a computer takes minutes, so make and delete
# one beforehand and the recording shows the usual speed.

Output demo.gif
Output demo.mp4

Set Shell bash
Set FontSize 16
Set Width 1200
Set Height 600

Set TypingSpeed 35ms

Type "pouch new shop"
Enter
Sleep 2.5s

Type "pouch ssh shop"
Enter
Sleep 2.5s

Type "docker --version && node --version"
Enter
Sleep 1.5s

Type "exit"
Enter
Sleep 700ms

Type "pouch cp shop shop2"
Enter
Sleep 4s

Type "pouch ls"
Enter
Sleep 2.5s

Hide
Type "pouch rm shop --yes && pouch rm shop2 --yes"
Enter
Sleep 4s
