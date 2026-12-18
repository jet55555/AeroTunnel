package token

import "testing"

func TestTokenEncodeDecodeAndTamperDetection(t *testing.T) {
	orig := NodeToken{
		Version:     1,
		Title:       "香港节点",
		ServerAddr:  "1.2.3.4:44961",
		PSK:         "dGVzdC1wc2stMTIzNDU2Nzg5MDEyMzQ1Njc4OTA",
		Cipher:      "aes-256-gcm",
		Transport:   "tls",
		SNI:         "cdn.cloudflare.net",
		ObfsPadding: true,
		Ports: []PortHint{
			{Name: "BTC", RemotePort: 5888, LocalPort: 5888, Protocol: "stratum"},
		},
	}

	enc, err := Encode(orig)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	dec, err := Decode(enc)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	if dec.ServerAddr != orig.ServerAddr || dec.PSK != orig.PSK || len(dec.Ports) != 1 || dec.Ports[0].RemotePort != 5888 {
		t.Fatalf("decoded mismatch: %+v", dec)
	}

	// Tampering any character must fail checksum
	tampered := enc[:len(enc)-1] + "A"
	if tampered == enc {
		tampered = enc[:len(enc)-1] + "B"
	}
	if _, err := Decode(tampered); err == nil {
		t.Fatal("expected tampered token to fail checksum verification")
	}
}
