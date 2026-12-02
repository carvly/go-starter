// Package storejws 验证 Apple Store 签名数据的 x5c 证书链和 ES256 签名，不解释业务字段。
package storejws

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const appleStoreLeafOID = "1.2.840.113635.100.6.11.1"

var ErrInvalid = errors.New("storejws: invalid signed data")

type header struct {
	Alg string   `json:"alg"`
	X5C []string `json:"x5c"`
}

type signedPayload struct {
	SignedDate int64 `json:"signedDate"`
}

// Verify 验证 compact JWS，把已验签 payload 解码到 out，并返回 signedDate。证书链按 signedDate 验证，
// 因而恢复旧交易不会因为旧叶证书现在已经过期而失败。
func Verify(data string, root *x509.Certificate, out any) (time.Time, error) {
	parts := strings.Split(data, ".")
	if len(parts) != 3 || root == nil {
		return time.Time{}, ErrInvalid
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: header encoding", ErrInvalid)
	}
	var h header
	if json.Unmarshal(headerBytes, &h) != nil || h.Alg != "ES256" || len(h.X5C) == 0 {
		return time.Time{}, fmt.Errorf("%w: header", ErrInvalid)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: payload encoding", ErrInvalid)
	}
	var meta signedPayload
	if json.Unmarshal(payload, &meta) != nil || meta.SignedDate <= 0 {
		return time.Time{}, fmt.Errorf("%w: signedDate", ErrInvalid)
	}
	signedAt := time.UnixMilli(meta.SignedDate)
	chain := make([]*x509.Certificate, len(h.X5C))
	for i, encoded := range h.X5C {
		der, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: certificate encoding", ErrInvalid)
		}
		chain[i], err = x509.ParseCertificate(der)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: certificate", ErrInvalid)
		}
	}
	if err := verifyChain(chain, root, signedAt); err != nil {
		return time.Time{}, err
	}
	key, ok := chain[0].PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve.Params().Name != "P-256" {
		return time.Time{}, fmt.Errorf("%w: leaf key", ErrInvalid)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) != 64 {
		return time.Time{}, fmt.Errorf("%w: signature", ErrInvalid)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(signature[:32])
	s := new(big.Int).SetBytes(signature[32:])
	if !ecdsa.Verify(key, digest[:], r, s) {
		return time.Time{}, fmt.Errorf("%w: signature", ErrInvalid)
	}
	if out != nil {
		if err := json.Unmarshal(payload, out); err != nil {
			return time.Time{}, fmt.Errorf("%w: payload", ErrInvalid)
		}
	}
	return signedAt, nil
}

func verifyChain(chain []*x509.Certificate, root *x509.Certificate, at time.Time) error {
	leaf := chain[0]
	foundOID := false
	for _, oid := range leaf.UnknownExtKeyUsage {
		if oid.String() == appleStoreLeafOID {
			foundOID = true
			break
		}
	}
	if !foundOID {
		return fmt.Errorf("%w: leaf certificate OID", ErrInvalid)
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	intermediates := x509.NewCertPool()
	for _, cert := range chain[1:] {
		intermediates.AddCert(cert)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return fmt.Errorf("%w: certificate chain", ErrInvalid)
	}
	return nil
}
