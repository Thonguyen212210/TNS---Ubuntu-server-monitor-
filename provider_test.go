package main

import (
	"net"
	"testing"
)

func TestClassifyProvider(t *testing.T) {
	cases := []struct {
		name      string
		dmi       string
		hostname  string
		ptr       string
		asn       string
		isp       string
		allowHost string
		goos      string
		wantKey   string
		wantBrand string
	}{
		{
			name:      "Contabo via PTR and ASN",
			dmi:       "QEMU Standard PC (i440FX + PIIX, 1996) SeaBIOS",
			hostname:  "vmi3793642",
			ptr:       "vmi3793642.contaboserver.net",
			asn:       "AS51167 Contabo GmbH",
			goos:      "linux",
			wantKey:   "contabo",
			wantBrand: "Contabo",
		},
		{
			name:      "Contabo fast local via vmi hostname only",
			dmi:       "QEMU Standard PC (i440FX + PIIX, 1996)",
			hostname:  "vmi3793642",
			goos:      "linux",
			wantKey:   "contabo",
			wantBrand: "Contabo",
		},
		{
			name:      "Contabo via allow-host",
			dmi:       "QEMU",
			hostname:  "my-box",
			allowHost: "contabo_manager.thonguyenstudio.io.vn",
			goos:      "linux",
			wantKey:   "contabo",
			wantBrand: "Contabo",
		},
		{
			name:      "CloudCone via ASN",
			dmi:       "Red Hat KVM SeaBIOS",
			hostname:  "10.0.8.15",
			asn:       "AS54600 CloudCone LLC",
			goos:      "linux",
			wantKey:   "cloudcone",
			wantBrand: "CloudCone",
		},
		{
			name:      "DigitalOcean via DMI",
			dmi:       "DigitalOcean Droplet",
			hostname:  "web-01",
			goos:      "linux",
			wantKey:   "digitalocean",
			wantBrand: "DigitalOcean",
		},
		{
			name:      "Generic KVM VPS",
			dmi:       "Red Hat KVM",
			hostname:  "10.0.8.15",
			goos:      "linux",
			wantKey:   "server",
			wantBrand: "TNS",
		},
		{
			name:      "macOS Local Host",
			hostname:  "MacBook-Air",
			goos:      "darwin",
			wantKey:   "mac",
			wantBrand: "macOS",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, _, bt, _ := classifyProvider(tc.dmi, tc.hostname, tc.ptr, tc.asn, tc.isp, tc.allowHost, tc.goos)
			if k != tc.wantKey || bt != tc.wantBrand {
				t.Fatalf("got (%q, %q), want (%q, %q)", k, bt, tc.wantKey, tc.wantBrand)
			}
		})
	}
}

func TestIsPublicUnicastAndCGNAT(t *testing.T) {
	if !isPublicUnicast(net.ParseIP("77.216.134.100")) {
		t.Fatalf("expected Contabo public IPv4 to be public unicast")
	}
	if !isPublicUnicast(net.ParseIP("2a02:c207:2379:3642::1")) {
		t.Fatalf("expected Contabo public IPv6 to be public unicast")
	}
	for _, priv := range []string{"127.0.0.1", "10.0.0.4", "172.17.0.1", "192.168.1.10", "fe80::1", "fd7a:115c:a1e0::1"} {
		if isPublicUnicast(net.ParseIP(priv)) {
			t.Fatalf("expected %s NOT to be public unicast", priv)
		}
	}
	if cgnatNet == nil || !cgnatNet.Contains(net.ParseIP("100.107.205.79")) {
		t.Fatalf("expected Tailscale IP to match CGNAT range 100.64.0.0/10")
	}
}
