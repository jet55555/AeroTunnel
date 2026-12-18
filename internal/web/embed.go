package web

import _ "embed"

//go:embed server.html
var ServerHTML []byte

//go:embed client.html
var ClientHTML []byte

//go:embed favicon.ico
var FaviconICO []byte
