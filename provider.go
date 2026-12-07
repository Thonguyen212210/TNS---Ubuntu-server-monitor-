package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
)

// ServerMeta describes the host cloud/VPS provider, network identity, and hardware summary.
type ServerMeta struct {
	Provider     string    `json:"provider"`
	ProviderName string    `json:"providerName"`
	BrandTitle   string    `json:"brandTitle"`
	BrandSub     string    `json:"brandSub"`
	Spec         string    `json:"spec,omitempty"`
	Location     string    `json:"location,omitempty"`
	PublicIP     string    `json:"publicIp,omitempty"`
	IPv6         string    `json:"ipv6,omitempty"`
	PTR          string    `json:"ptr,omitempty"`
	ASN          string    `json:"asn,omitempty"`
	ISP          string    `json:"isp,omitempty"`
	ConsoleHost  string    `json:"consoleHost,omitempty"`
	FQDN         string    `json:"fqdn,omitempty"`
	TailscaleIP  string    `json:"tailscaleIp,omitempty"`
	UpdatedAt    time.Time `json:"-"`
}

var (
	metaMu      sync.RWMutex
	metaCache   *ServerMeta
	metaHTTP    = &http.Client{Timeout: 3500 * time.Millisecond}
	reContaboVM = regexp.MustCompile(`(?i)^vmi\d+`)
	cgnatNet    = func() *net.IPNet {
		_, n, _ := net.ParseCIDR("100.64.0.0/10")
		return n
	}()
)

func initServerMeta() {
	go func() {
		// Brief yield lets initAzure() probe IMDS first on Azure VMs so Azure never flashes non-Azure.
		time.Sleep(150 * time.Millisecond)
		refreshServerMeta()
		tick := time.NewTicker(6 * time.Hour)
		defer tick.Stop()
		for range tick.C {
			refreshServerMeta()
		}
	}()
}

// getServerMeta returns cached provider/server metadata, falling back immediately to fast
// local-only detection (<2ms) before the initial background lookup completes.
func getServerMeta() ServerMeta {
	metaMu.RLock()
	m := metaCache
	metaMu.RUnlock()
	if m != nil {
		cp := *m
		if h := strings.TrimSpace(*flagAllowHost); h != "" {
			cp.ConsoleHost = h
		}
		return cp
	}
	return collectServerMeta(false)
}

func refreshServerMeta() {
	m := collectServerMeta(true)
	metaMu.Lock()
	metaCache = &m
	metaMu.Unlock()
}

func collectServerMeta(allowNetwork bool) ServerMeta {
	host, _ := os.Hostname()
	allowHost := strings.TrimSpace(*flagAllowHost)
	pub4, pub6, tsIP := localNetAddresses()
	dmi := readDMIHint()

	m := ServerMeta{
		PublicIP:    pub4,
		IPv6:        pub6,
		TailscaleIP: tsIP,
		ConsoleHost: allowHost,
		UpdatedAt:   time.Now(),
	}

	if allowNetwork && isAzureEnvFast() {
		md := getIMDSCached()
		if md != nil {
			azIP, azFQDN := getLocalAzurePublicNet()
			if azIP != "" {
				m.PublicIP = azIP
			}
			m.FQDN = azFQDN
			m.Location = md.Compute.Location
			m.Spec = md.Compute.VMSize
			m.Provider = "azure"
			m.ProviderName = "Microsoft Azure"
			m.BrandTitle = "Azure"
			m.BrandSub = "Cloud Console"
			return m
		}
	}

	if allowNetwork && pub4 != "" {
		m.PTR = lookupPTR(pub4)
	}
	if allowNetwork && !*flagNoGeo {
		enrichViaIPAPI(&m)
	}

	m.Spec = collectHardwareSpec()
	m.Provider, m.ProviderName, m.BrandTitle, m.BrandSub = classifyProvider(dmi, host, m.PTR, m.ASN, m.ISP, allowHost, runtime.GOOS)
	return m
}

func isAzureEnvFast() bool {
	if isAzureEnv() {
		return true
	}
	return getIMDSCached() != nil
}

func localNetAddresses() (pub4, pub6, tsIP string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", "", ""
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		n := ifc.Name
		if strings.HasPrefix(n, "docker") || strings.HasPrefix(n, "br-") || strings.HasPrefix(n, "veth") {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP == nil {
				continue
			}
			ip := ipn.IP
			if v4 := ip.To4(); v4 != nil {
				if cgnatNet != nil && cgnatNet.Contains(v4) {
					if tsIP == "" && (strings.HasPrefix(n, "tailscale") || strings.HasPrefix(n, "utun")) {
						tsIP = v4.String()
					}
					continue
				}
				if pub4 == "" && isPublicUnicast(v4) {
					pub4 = v4.String()
				}
			} else if pub6 == "" && isPublicUnicast(ip) {
				pub6 = ip.String()
			}
		}
	}
	return pub4, pub6, tsIP
}

func isPublicUnicast(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() &&
		!ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsMulticast()
}

func readDMIHint() string {
	var parts []string
	for _, p := range []string{
		"/sys/class/dmi/id/sys_vendor",
		"/sys/class/dmi/id/product_name",
		"/sys/class/dmi/id/bios_vendor",
		"/sys/class/dmi/id/chassis_vendor",
	} {
		if b, err := os.ReadFile(p); err == nil {
			s := strings.TrimSpace(string(b))
			if s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, " ")
}

func lookupPTR(ip string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	names, err := net.DefaultResolver.LookupAddr(ctx, ip)
	if err != nil || len(names) == 0 {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSpace(names[0]), ".")
}

func enrichViaIPAPI(m *ServerMeta) {
	req, err := http.NewRequest("GET", "http://ip-api.com/json/?fields=status,country,regionName,city,isp,org,as,reverse,query", nil)
	if err != nil {
		return
	}
	resp, err := metaHTTP.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var res struct {
		Status  string `json:"status"`
		Country string `json:"country"`
		Region  string `json:"regionName"`
		City    string `json:"city"`
		ISP     string `json:"isp"`
		Org     string `json:"org"`
		AS      string `json:"as"`
		Reverse string `json:"reverse"`
		Query   string `json:"query"`
	}
	if json.Unmarshal(b, &res) != nil || res.Status != "success" {
		return
	}
	if m.PublicIP == "" && net.ParseIP(res.Query) != nil {
		m.PublicIP = res.Query
	}
	if m.PTR == "" && res.Reverse != "" {
		m.PTR = strings.TrimSuffix(res.Reverse, ".")
	}
	if res.AS != "" {
		m.ASN = res.AS
	}
	if res.Org != "" {
		m.ISP = res.Org
	} else if res.ISP != "" {
		m.ISP = res.ISP
	}
	if m.Location == "" {
		switch {
		case res.City != "" && res.Country != "":
			m.Location = res.City + ", " + res.Country
		case res.Region != "" && res.Country != "":
			m.Location = res.Region + ", " + res.Country
		default:
			m.Location = res.Country
		}
	}
}

func collectHardwareSpec() string {
	var parts []string
	if n, err := cpu.Counts(true); err == nil && n > 0 {
		parts = append(parts, fmt.Sprintf("%d vCPU", n))
	}
	if vm, err := mem.VirtualMemory(); err == nil && vm.Total > 0 {
		gb := float64(vm.Total) / (1024 * 1024 * 1024)
		if gb >= 10 {
			parts = append(parts, fmt.Sprintf("%.0f GB RAM", gb))
		} else {
			parts = append(parts, fmt.Sprintf("%.1f GB RAM", gb))
		}
	}
	if u, err := disk.Usage("/"); err == nil && u.Total > 0 {
		gb := float64(u.Total) / (1024 * 1024 * 1024)
		parts = append(parts, fmt.Sprintf("%.0f GB Disk", gb))
	}
	return strings.Join(parts, " · ")
}

type providerRule struct {
	key        string
	name       string
	brandTitle string
	brandSub   string
	tokens     []string
}

var providerRules = []providerRule{
	{key: "azure", name: "Microsoft Azure", brandTitle: "Azure", brandSub: "Cloud Console", tokens: []string{"microsoft corporation", "cloudapp.azure.com"}},
	{key: "contabo", name: "Contabo", brandTitle: "Contabo", brandSub: "VPS Console", tokens: []string{"contabo", "contaboserver"}},
	{key: "cloudcone", name: "CloudCone", brandTitle: "CloudCone", brandSub: "VPS Console", tokens: []string{"cloudcone", "as54600"}},
	{key: "hetzner", name: "Hetzner Cloud", brandTitle: "Hetzner", brandSub: "Cloud Console", tokens: []string{"hetzner"}},
	{key: "digitalocean", name: "DigitalOcean", brandTitle: "DigitalOcean", brandSub: "Droplet Console", tokens: []string{"digitalocean"}},
	{key: "vultr", name: "Vultr", brandTitle: "Vultr", brandSub: "Cloud Console", tokens: []string{"vultr", "choopa"}},
	{key: "linode", name: "Akamai / Linode", brandTitle: "Linode", brandSub: "VPS Console", tokens: []string{"linode", "akamai connected cloud"}},
	{key: "ovh", name: "OVHcloud", brandTitle: "OVHcloud", brandSub: "VPS Console", tokens: []string{"ovh"}},
	{key: "aws", name: "Amazon Web Services", brandTitle: "AWS", brandSub: "EC2 Console", tokens: []string{"amazon ec2", "amazonaws.com"}},
	{key: "gcp", name: "Google Cloud", brandTitle: "GCP", brandSub: "Compute Console", tokens: []string{"google compute engine"}},
}

func classifyProvider(dmi, hostname, ptr, asn, isp, allowHost, goos string) (key, name, brandTitle, brandSub string) {
	haystack := strings.ToLower(strings.Join([]string{ptr, asn, isp, dmi, allowHost, hostname}, " "))
	for _, r := range providerRules {
		for _, tok := range r.tokens {
			if strings.Contains(haystack, tok) {
				return r.key, r.name, r.brandTitle, r.brandSub
			}
		}
	}
	if reContaboVM.MatchString(strings.TrimSpace(hostname)) {
		return "contabo", "Contabo", "Contabo", "VPS Console"
	}
	if goos == "darwin" {
		return "mac", "macOS Host", "macOS", "Server Console"
	}
	return "server", "Linux Server", "TNS", "Server Console"
}

func hasDockerAvailable() bool {
	return dockerSocket() != "" || *flagDemo
}
