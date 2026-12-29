package main

/*
	security.go - checks that every request passes before it is handled

	  behind a reverse proxy, take the address, name and scheme of the browser
	  from the headers the proxy adds
	  refuse requests that another web site makes with the user's login
	  keep other web sites from showing the page inside their own
*/

import (
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"imuslab.com/dezkvm/dezkvmd/mod/settings"
)

// secured puts the checks in front of all routes.
func secured(next http.Handler) http.Handler {
	origin := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if comesFromProxy(r) {
			r = asSentByBrowser(r)
		}
		header := w.Header()
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "same-origin")
		header.Set("Content-Security-Policy", "frame-ancestors 'self'; object-src 'none'; base-uri 'self'")
		if err := checkOrigin(origin, r); err != nil {
			log.Printf("Refused %s %s for %s, it was sent by another web site (%s)\n", r.Method, r.URL.Path, r.RemoteAddr, r.Header.Get("Origin"))
			respondError(w, http.StatusForbidden, errors.New("this request came from another web site"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkOrigin refuses requests from other web sites. Reading is only allowed
// to them for the page itself: everything else, websockets included, may
// change something or show what belongs to the user.
func checkOrigin(origin *http.CrossOriginProtection, r *http.Request) error {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			strict := *r
			strict.Method = http.MethodPost // Check lets GET through
			r = &strict
		}
	}
	return origin.Check(r)
}

/* ---- Reverse proxy ---- */

// comesFromProxy tells whether the request was sent by a reverse proxy from
// the host settings. Only then its headers can be trusted.
func comesFromProxy(r *http.Request) bool {
	known, err := settings.ParseProxies(settingsStore.Host().ReverseProxy)
	if err != nil || len(known) == 0 {
		return false
	}
	return isProxy(known, r.RemoteAddr)
}

func isProxy(known []netip.Prefix, remote string) bool {
	from, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	address := from.Addr().Unmap().WithZone("")
	for _, network := range known {
		if network.Contains(address) {
			return true
		}
	}
	return false
}

// asSentByBrowser returns the request as if it had come without the proxy.
func asSentByBrowser(r *http.Request) *http.Request {
	copied := *r
	target := *r.URL
	copied.URL = &target

	// Every proxy adds the address it got the request from at the end. What
	// is in front of that can be made up by the browser.
	forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	last := strings.TrimSpace(forwarded[strings.LastIndex(forwarded, ",")+1:])
	if address, err := netip.ParseAddr(last); err == nil {
		copied.RemoteAddr = net.JoinHostPort(address.String(), "0")
	} else if from, err := netip.ParseAddrPort(last); err == nil {
		copied.RemoteAddr = from.String()
	}
	if host := r.Header.Get("X-Forwarded-Host"); host != "" && !strings.ContainsAny(host, ", /") {
		copied.Host = host
	}
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		copied.URL.Scheme = "https" // makes the login cookie Secure
	}
	return &copied
}

// plainHTTP answers requests without TLS: those from the reverse proxy like
// any other, everybody else is sent to HTTPS on the same port.
func plainHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if comesFromProxy(r) {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Proto") != "" {
			from, _, _ := net.SplitHostPort(r.RemoteAddr)
			http.Error(w, "DezKVM does not know this reverse proxy yet. Open DezKVM without it and enter "+from+
				" as the address of the reverse proxy in the host settings.", http.StatusForbidden)
			return
		}
		to := url.URL{Scheme: "https", Host: r.Host, Path: r.URL.Path, RawQuery: r.URL.RawQuery}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, to.String(), http.StatusTemporaryRedirect)
	})
}
