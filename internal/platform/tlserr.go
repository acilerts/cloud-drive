package platform

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"strings"
)

func IsTLSError(err error) bool {
	if err == nil {
		return false
	}
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	var header tls.RecordHeaderError
	var verify *tls.CertificateVerificationError
	if errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &host) ||
		errors.As(err, &header) || errors.As(err, &verify) {
		return true
	}
	return strings.Contains(err.Error(), "tls:")
}
