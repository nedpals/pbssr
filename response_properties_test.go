package pbssr

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"
)

func FuzzCopyPageHeaders(f *testing.F) {
	f.Add(uint16(60), uint16(300), uint8(0))
	f.Add(uint16(300), uint16(60), uint8(5))
	f.Add(uint16(0), uint16(30), uint8(10))
	f.Add(uint16(60), uint16(0), uint8(15))
	f.Fuzz(func(t *testing.T, hostAge, pageAge uint16, flags uint8) {
		hostCache := fmt.Sprintf("public, max-age=%d", hostAge)
		pageCache := fmt.Sprintf("public, max-age=%d", pageAge)
		wantCache := fmt.Sprintf("public, max-age=%d", min(hostAge, pageAge))
		switch flags & 3 {
		case 1:
			hostCache, wantCache = "private, no-store", "private, no-store"
		case 2:
			pageCache, wantCache = "no-store", "no-store"
		case 3:
			pageCache = fmt.Sprintf("public, s-maxage=%d", pageAge)
			age := min(hostAge, pageAge)
			wantCache = fmt.Sprintf("public, max-age=%d, s-maxage=%d", age, age)
		}

		hostCookie := fmt.Sprintf("sample=%d; Expires=Wed, 09 Jun 2032 10:18:14 GMT", hostAge)
		pageCookie := fmt.Sprintf("sample=%d; Path=/preview", pageAge)
		host := http.Header{
			"content-security-policy": {"default-src 'self'"},
			"cache-control":           {hostCache},
			"Connection":              {"x-host-hop"},
			"X-Host-Hop":              {"host"},
			"Trailer:X-Late":          {"host trailer"},
			"Vary":                    {"Accept-Language, X-Theme"},
			"Set-Cookie":              {hostCookie},
		}
		page := http.Header{
			"Content-Security-Policy": {"default-src 'none'"},
			"Cache-Control":           {pageCache},
			"Content-Length":          {"900"},
			"Transfer-Encoding":       {"chunked"},
			"cONNECTION":              {" x-page-hop , X-Other-Hop "},
			"X-Page-Hop":              {"page"},
			"X-Other-Hop":             {"page"},
			"X-Host-Hop":              {"page"},
			"X-Late":                  {"page"},
			"Sample Name":             {"sample"},
			"X-Sample":                {"one", "sample\x00value", "two"},
			"vArY":                    {"accept-language, Accept-Encoding", "x-theme, ACCEPT-ENCODING"},
			"sEt-CooKie":              {pageCookie, hostCookie, pageCookie},
		}
		wantVary := []string{"Accept-Language, X-Theme", "Accept-Encoding"}
		if flags&4 != 0 {
			page.Add("Vary", "*")
			wantVary = []string{"*"}
		}
		if flags&8 != 0 {
			page["x-sample"] = page["X-Sample"]
			delete(page, "X-Sample")
		}

		CopyPageHeaders(host, page)
		want := http.Header{
			"content-security-policy": {"default-src 'self'"},
			"Connection":              {"x-host-hop"},
			"X-Host-Hop":              {"host"},
			"Trailer:X-Late":          {"host trailer"},
			"Cache-Control":           {wantCache},
			"Set-Cookie":              {hostCookie, pageCookie},
			"Vary":                    wantVary,
			"X-Sample":                {"one", "two"},
		}
		if !maps.EqualFunc(host, want, slices.Equal) {
			t.Errorf("merged headers = %v, want %v", host, want)
		}
	})
}
