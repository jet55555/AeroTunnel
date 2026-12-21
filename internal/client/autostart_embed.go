package client

import _ "embed"

// embeddedAutoStartScript is the canonical Windows scheduled-task helper. It is
// embedded so in-place upgrades from packages without the new .ps1 helper still
// get a working 开机自启 setting. The same file is shipped in the Windows zip.
//
//go:embed assets/autostart-client.ps1
var embeddedAutoStartScript []byte
