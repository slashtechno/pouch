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

Type "pouch new shop"
Enter
Sleep 4s

Type "pouch ssh shop"
Enter
Sleep 4s

Type "docker --version && node --version"
Enter
Sleep 2s

Type "exit"
Enter
Sleep 1s

Type "pouch cp shop shop2"
Enter
Sleep 5s

Type "pouch ls"
Enter
Sleep 3s

Hide
Type "pouch rm shop --yes && pouch rm shop2 --yes"
Enter
Sleep 4s
