package history

import "strings"

// NoiseGroup is a set of hosts that browsers and systems contact on their own.
type NoiseGroup struct {
	Name     string
	Patterns []string // host, *.domain or host/path
}

// Noise is hidden by default. It is limited to background traffic: analytics and
// ads are requested by the page being tested, so they are left visible.
var Noise = []NoiseGroup{
	// https://support.mozilla.org/en-US/kb/domains-allow-firefox, without the
	// hosts a person may visit, such as addons.mozilla.org.
	{"Firefox", []string{
		"detectportal.firefox.com", "firefox-portal-detection.com",
		"aus5.mozilla.org", "firefox.settings.services.mozilla.com",
		"firefox-settings-attachments.cdn.mozilla.net", "content-signature-2.cdn.mozilla.net",
		"incoming.telemetry.mozilla.org", "tracking-protection.cdn.mozilla.net",
		"location.services.mozilla.com", "token.services.mozilla.com", "*.sync.services.mozilla.com",
		"ciscobinary.openh264.org", "redirector.gvt1.com", "clients2.googleusercontent.com",
		"versioncheck.addons.mozilla.org", "services.addons.mozilla.org",
		"contile-images.services.mozilla.com", "merino.services.mozilla.com",
		"spocs.getpocket.com", "ads.mozilla.org",
		"mozilla.cloudflare-dns.com", "firefox.dns.nextdns.io", "doh.xfinity.com", "dns.shaw.ca",
		"private.canadianshield.cira.ca",
		// Not in that article, but commonly seen.
		"push.services.mozilla.com", "contile.services.mozilla.com", "shavar.services.mozilla.com",
		"normandy.cdn.mozilla.net", "getpocket.cdn.mozilla.net", "img-getpocket.cdn.mozilla.net",
	}},
	// Partly from https://support.google.com/chrome/a/answer/6334001
	{"Chrome", []string{
		"safebrowsing.googleapis.com", "safebrowsingrealtime.googleapis.com", "safebrowsing.google.com",
		"safebrowsing-cache.google.com", "sb-ssl.google.com",
		"tools.google.com", "update.googleapis.com", "edgedl.me.gvt1.com",
		"clients2.google.com", "clients4.google.com", "clientservices.googleapis.com",
		"optimizationguide-pa.googleapis.com", "content-autofill.googleapis.com",
		"connectivitycheck.gstatic.com", "accounts.google.com/ListAccounts",
		"www.gstatic.com/generate_204", "www.google.com/generate_204", "play.googleapis.com/generate_204",
		"www.googleapis.com/generate_204", "accounts.google.com/generate_204",
	}},
	{"Connectivity checks", []string{
		"captive.apple.com", "www.msftconnecttest.com", "www.msftncsi.com",
		"connectivity-check.ubuntu.com", "nmcheck.gnome.org", "network-test.debian.org",
		"ping.archlinux.org", "fedoraproject.org/static/hotspot.txt",
	}},
	{"Certificate status", []string{
		"ocsp.digicert.com", "ocsp.pki.goog", "o.pki.goog", "*.o.lencr.org", "ocsp.sectigo.com",
		"ocsp.usertrust.com", "ocsp.comodoca.com", "ocsp.globalsign.com", "ocsp.entrust.net", "*.amazontrust.com",
	}},
}

var (
	noiseExact    = map[string]bool{}
	noiseSuffixes []string
)

func init() {
	for _, g := range Noise {
		for _, p := range g.Patterns {
			if s, ok := strings.CutPrefix(p, "*"); ok {
				noiseSuffixes = append(noiseSuffixes, s)
			} else {
				noiseExact[p] = true
			}
		}
	}
}

// IsNoise reports background traffic of the browser or the system.
func IsNoise(e *Entry) bool {
	host := strings.ToLower(e.Host)
	p, _, _ := strings.Cut(e.Path, "?")
	if noiseExact[host] || noiseExact[host+p] {
		return true
	}
	for _, s := range noiseSuffixes {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}
