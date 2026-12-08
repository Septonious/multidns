package direct

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
)

func LoadCertificates(certFile, keyFile, caFile string) (tls.Certificate, *x509.CertPool, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil { return tls.Certificate{}, nil, err }
	pem, err := os.ReadFile(caFile)
	if err != nil { return tls.Certificate{}, nil, err }
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) { return tls.Certificate{}, nil, errors.New("no CA certificate in file") }
	return cert, pool, nil
}
