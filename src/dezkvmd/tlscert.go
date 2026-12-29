package main

/*
	tlscert.go - the certificate for HTTPS

	Without an own certificate in the config folder dezkvmd makes one. It names
	the addresses and host names under which the page can be reached, so it is
	renewed when a new one shows up: with DHCP the address may only come after
	dezkvmd has started, or change later. A certificate that somebody else made
	is never touched.
*/

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	TLS_CERT_FILE = "cert.pem"
	TLS_KEY_FILE  = "key.pem"

	certOrganization = "DezKVM"
	certName         = "DezKVM Self-Signed"
	certLifetime     = 10 * 365 * 24 * time.Hour
	certRenewBefore  = 30 * 24 * time.Hour
	certMaxEntries   = 40 // old addresses and names are dropped beyond this
	certCheckTime    = time.Minute
)

// certificate is the one in use. It can be replaced while the server runs.
type certificate struct {
	certPath, keyPath string

	mu   sync.Mutex
	pair *tls.Certificate
}

// certNames is what a certificate has to be valid for.
type certNames struct {
	hosts     []string
	addresses []net.IP
}

// loadCertificate reads the certificate from the config folder. If there is
// none, or ours does not fit any more, it makes a new one.
func loadCertificate(configDir string) (*certificate, error) {
	c := &certificate{
		certPath: filepath.Join(configDir, TLS_CERT_FILE),
		keyPath:  filepath.Join(configDir, TLS_KEY_FILE),
	}
	pair, err := tls.LoadX509KeyPair(c.certPath, c.keyPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		log.Println("Making a self-signed TLS certificate")
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return nil, err
		}
		if err := writePEM(c.keyPath, "EC PRIVATE KEY", der, 0600); err != nil {
			return nil, err
		}
		return c, c.issue(key, currentCertNames(), nil)
	case err != nil:
		return nil, fmt.Errorf("the TLS certificate cannot be used: %w", err)
	}
	if pair.Leaf == nil {
		if pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0]); err != nil {
			return nil, fmt.Errorf("the TLS certificate cannot be used: %w", err)
		}
	}
	c.pair = &pair
	c.refresh()
	return c, nil
}

func (c *certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pair, nil
}

// keepFresh renews the certificate when the network of the host changes.
func (c *certificate) keepFresh() {
	for range time.Tick(certCheckTime) {
		c.refresh()
	}
}

// refresh renews the certificate if it is ours and something is missing.
func (c *certificate) refresh() {
	c.renewFor(currentCertNames(), time.Now())
}

func (c *certificate) renewFor(names certNames, now time.Time) {
	pair, _ := c.get(nil)
	old := pair.Leaf
	reason := missingInCert(old, names, now)
	if reason == "" || !isOwnCertificate(old) {
		return
	}
	key, ok := pair.PrivateKey.(crypto.Signer)
	if !ok {
		return
	}
	if err := c.issue(key, names, old); err != nil {
		log.Printf("Renewing the TLS certificate failed: %v\n", err)
		return
	}
	log.Printf("Renewed the TLS certificate: %s. Browsers ask once more whether to trust it.\n", reason)
}

func isOwnCertificate(cert *x509.Certificate) bool {
	return cert.Subject.CommonName == certName && slices.Equal(cert.Subject.Organization, []string{certOrganization}) &&
		bytes.Equal(cert.RawIssuer, cert.RawSubject)
}

// missingInCert says why the certificate has to be renewed, "" if it is good.
// IPv6 addresses change all the time, so a new one is no reason.
func missingInCert(cert *x509.Certificate, names certNames, now time.Time) string {
	if now.After(cert.NotAfter.Add(-certRenewBefore)) {
		return "it runs out on " + cert.NotAfter.Format(time.DateOnly)
	}
	for _, address := range names.addresses {
		if address.To4() != nil && !slices.ContainsFunc(cert.IPAddresses, address.Equal) {
			return "the host has the address " + address.String() + " now"
		}
	}
	for _, host := range names.hosts {
		if !slices.Contains(cert.DNSNames, host) {
			return "the host is called " + host + " now"
		}
	}
	return ""
}

// issue makes a certificate with this key and puts it into use. What was in
// the old one stays, so going back to an earlier network needs no new one.
func (c *certificate) issue(key crypto.Signer, names certNames, old *x509.Certificate) error {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	template := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{Organization: []string{certOrganization}, CommonName: certName},
		// The clock of a board without a battery may be behind at the start
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().Add(certLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              slices.Clone(names.hosts),
		IPAddresses:           slices.Clone(names.addresses),
	}
	if old != nil {
		for _, host := range old.DNSNames {
			if len(template.DNSNames) < certMaxEntries && !slices.Contains(template.DNSNames, host) {
				template.DNSNames = append(template.DNSNames, host)
			}
		}
		for _, address := range old.IPAddresses {
			if len(template.IPAddresses) < certMaxEntries && address.To4() != nil && !slices.ContainsFunc(template.IPAddresses, address.Equal) {
				template.IPAddresses = append(template.IPAddresses, address)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, key.Public(), key)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	if err := writePEM(c.certPath, "CERTIFICATE", der, 0644); err != nil {
		return err
	}
	c.mu.Lock()
	c.pair = &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
	c.mu.Unlock()
	return nil
}

var (
	hostLabel        = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	containerNetwork = regexp.MustCompile(`^(docker|br-|veth|virbr|cni|flannel|podman)`)
)

// currentCertNames collects how the page can be reached now.
func currentCertNames() certNames {
	names := certNames{
		hosts:     []string{"localhost"},
		addresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	if system, err := os.Hostname(); err == nil {
		names.addHost(system)
	}
	interfaces, _ := net.Interfaces()
	for _, card := range interfaces {
		if containerNetwork.MatchString(card.Name) {
			continue // comes and goes with every container
		}
		all, _ := card.Addrs()
		for _, address := range all {
			network, ok := address.(*net.IPNet)
			if ok && !network.IP.IsLoopback() && !network.IP.IsLinkLocalUnicast() && len(names.addresses) < certMaxEntries {
				names.addresses = append(names.addresses, network.IP)
			}
		}
	}
	return names
}

// addHost adds a host name, and how it is found with mDNS.
func (n *certNames) addHost(name string) {
	name, _, _ = strings.Cut(strings.ToLower(name), ".")
	if !hostLabel.MatchString(name) || slices.Contains(n.hosts, name) {
		return
	}
	n.hosts = append(n.hosts, name, name+".local")
}

// writePEM replaces the file in one step, so a power cut leaves the old one.
func writePEM(path, kind string, der []byte, mode os.FileMode) error {
	next := path + ".new"
	file, err := os.OpenFile(next, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	err = pem.Encode(file, &pem.Block{Type: kind, Bytes: der})
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(next, path)
}
