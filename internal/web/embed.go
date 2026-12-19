package web

import _ "embed"

//go:embed server.html
var ServerHTML []byte

//go:embed client.html
var ClientHTML []byte

//go:embed client_fleet.js
var ClientFleetJS []byte

//go:embed favicon.ico
var FaviconICO []byte

//go:embed client_favicon.ico
var ClientFaviconICO []byte
