package web

import _ "embed"

//go:embed server.html
var ServerHTML []byte

//go:embed client.html
var ClientHTML []byte

//go:embed client_fleet.js
var ClientFleetJS []byte

//go:embed server_fleet_control.js
var ServerFleetControlJS []byte

//go:embed client_control.js
var ClientControlJS []byte

//go:embed client_gpu_gateway.js
var ClientGPUGatewayJS []byte

//go:embed server_gpu_control.js
var ServerGPUControlJS []byte

//go:embed server_gpu_presets.js
var ServerGPUPresetsJS []byte

//go:embed server_fault_control.js
var ServerFaultControlJS []byte

//go:embed server_license.js
var ServerLicenseJS []byte

//go:embed license_payment_qr.png
var LicensePaymentQRPNG []byte

//go:embed favicon.ico
var FaviconICO []byte

//go:embed client_favicon.ico
var ClientFaviconICO []byte
