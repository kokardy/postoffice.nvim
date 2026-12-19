Output demo.gif

Set Shell "bash"
Set FontFamily "Noto Sans Mono"
Set FontSize 14
Set Width 1600
Set Height 800
Set Padding 16
Set WindowBar Colorful
Set BorderRadius 8
Set Margin 14
Set MarginFill "#16161e"
Set Theme "TokyoNight"
Set Framerate 24
Set TypingSpeed 45ms

Hide
Type "nvim -u demo_init.lua work.toml"
Enter
Sleep 1.5s
Show

Sleep 1s

Type "/api_token"
Enter
Sleep 0.3s
Type ":PostofficeHover"
Enter
Sleep 1.8s
Screenshot screenshot_hover.png

Escape
Sleep 0.4s

Type "/draft"
Enter
Sleep 0.3s
Type "ciw"
Type "published"
Escape
Sleep 0.6s

Type ":PostofficeRun"
Enter
Sleep 1.8s
Screenshot screenshot_body.png

Ctrl+w
Type "l"
Sleep 0.4s

Type "4"
Sleep 1.8s
Screenshot screenshot_verbose.png

Type "5"
Sleep 1.8s
Screenshot screenshot_tests.png

Type "1"
Sleep 1.2s

Hide
Type ":qa!"
Enter
Sleep 0.5s
