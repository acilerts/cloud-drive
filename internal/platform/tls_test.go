package platform

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type testPKI struct{ caPEM, certPEM, keyPEM []byte }

func mustNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newTestPKI(t *testing.T) testPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	mustNoErr(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	mustNoErr(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	mustNoErr(t, err)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	mustNoErr(t, err)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	mustNoErr(t, err)
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	mustNoErr(t, err)

	return testPKI{
		caPEM:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		keyPEM:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	}
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	mustNoErr(t, os.WriteFile(path, data, 0o600))
	return path
}

func TestServiceTLS(t *testing.T) {
	pki := newTestPKI(t)
	other := newTestPKI(t)

	serverCfg, err := ServerTLSConfig(
		writeTemp(t, "cert.pem", pki.certPEM),
		writeTemp(t, "key.pem", pki.keyPEM),
	)
	mustNoErr(t, err)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = serverCfg
	srv.StartTLS()
	defer srv.Close()

	goodCfg, err := ClientTLSConfig(writeTemp(t, "ca.pem", pki.caPEM))
	mustNoErr(t, err)
	good := &http.Client{Transport: &http.Transport{TLSClientConfig: goodCfg}}
	resp, err := good.Get(srv.URL)
	if err != nil {
		t.Fatalf("klijent sa ispravnim CA mora da uspe: %v", err)
	}
	resp.Body.Close()

	if _, err := (&http.Client{}).Get(srv.URL); err == nil {
		t.Fatal("klijent bez našeg CA ne sme da prihvati sertifikat")
	}

	wrongCfg, err := ClientTLSConfig(writeTemp(t, "other.pem", other.caPEM))
	mustNoErr(t, err)
	wrong := &http.Client{Transport: &http.Transport{TLSClientConfig: wrongCfg}}
	if _, err := wrong.Get(srv.URL); err == nil {
		t.Fatal("klijent sa tuđim CA ne sme da prihvati sertifikat")
	}

	plainURL := "http" + srv.URL[len("https"):]
	if resp, err := (&http.Client{}).Get(plainURL); err == nil {
		resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Fatalf("običan HTTP ne sme da uspe, status=%d", resp.StatusCode)
		}
	}
}

func TestClientTLSConfigRejectsBadCA(t *testing.T) {
	if _, err := ClientTLSConfig(writeTemp(t, "ca.pem", []byte("nije sertifikat"))); err == nil {
		t.Fatal("očekivana greška za neispravan CA fajl")
	}
	if _, err := ClientTLSConfig(filepath.Join(t.TempDir(), "nema.pem")); err == nil {
		t.Fatal("očekivana greška za nepostojeći fajl")
	}
}

func TestClientTLSFromEnv(t *testing.T) {
	t.Setenv("TLS_CA_FILE", "")
	cfg, err := ClientTLSFromEnv()
	if err != nil || cfg != nil {
		t.Fatalf("bez TLS_CA_FILE očekivano (nil, nil), dobijeno (%v, %v)", cfg, err)
	}

	pki := newTestPKI(t)
	t.Setenv("TLS_CA_FILE", writeTemp(t, "ca.pem", pki.caPEM))
	cfg, err = ClientTLSFromEnv()
	if err != nil || cfg == nil || cfg.RootCAs == nil {
		t.Fatalf("očekivana konfiguracija sa CA, dobijeno (%v, %v)", cfg, err)
	}
}

func TestListenAndServeRequiresBothTLSVars(t *testing.T) {
	t.Setenv("TLS_CERT_FILE", "/negde/cert.pem")
	t.Setenv("TLS_KEY_FILE", "")
	if err := ListenAndServe(&http.Server{}); err == nil {
		t.Fatal("samo jedan od TLS_CERT_FILE i TLS_KEY_FILE mora da bude greška")
	}
}
