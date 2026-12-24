package localstore

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidSignature = errors.New("invalid or malformed localstore signature")
	ErrExpiredSignature = errors.New("localstore signature has expired")
)

const signatureAlgorithm = "HMAC-SHA256"

type Signer struct {
	secret []byte
}

func NewSigner(secret []byte) (*Signer, error) {
	if len(secret) < 32 {
		return nil, errors.New("localstore signer secret must be at least 32 bytes")
	}
	copied := make([]byte, len(secret))
	copy(copied, secret)
	return &Signer{secret: copied}, nil
}

type SinglePutClaims struct {
	Key                string
	UploadID           string
	ItemID             string
	SizeBytes          int64
	ContentType        string
	ContentDisposition string
	ExpiresAt          int64
}

func (s *Signer) SignSinglePut(c SinglePutClaims) url.Values {
	q := url.Values{}
	q.Set("X-Media-Alg", signatureAlgorithm)
	q.Set("X-Media-Upload", c.UploadID)
	q.Set("X-Media-Item", c.ItemID)
	q.Set("X-Media-Size", strconv.FormatInt(c.SizeBytes, 10))
	q.Set("X-Media-Type", c.ContentType)
	if c.ContentDisposition != "" {
		q.Set("X-Media-Disp", c.ContentDisposition)
	}
	q.Set("X-Media-Expires", strconv.FormatInt(c.ExpiresAt, 10))
	q.Set("X-Media-Sig", s.mac(singlePutCanonical(c)))
	return q
}

func (s *Signer) VerifySinglePut(key string, q url.Values, now time.Time) (SinglePutClaims, error) {
	if q.Get("X-Media-Alg") != signatureAlgorithm {
		return SinglePutClaims{}, ErrInvalidSignature
	}
	sizeBytes, err := strconv.ParseInt(q.Get("X-Media-Size"), 10, 64)
	if err != nil || sizeBytes < 0 {
		return SinglePutClaims{}, ErrInvalidSignature
	}
	expiresAt, err := strconv.ParseInt(q.Get("X-Media-Expires"), 10, 64)
	if err != nil || expiresAt <= 0 {
		return SinglePutClaims{}, ErrInvalidSignature
	}
	claims := SinglePutClaims{
		Key:                key,
		UploadID:           q.Get("X-Media-Upload"),
		ItemID:             q.Get("X-Media-Item"),
		SizeBytes:          sizeBytes,
		ContentType:        q.Get("X-Media-Type"),
		ContentDisposition: q.Get("X-Media-Disp"),
		ExpiresAt:          expiresAt,
	}
	if claims.UploadID == "" || claims.ItemID == "" || claims.ContentType == "" {
		return SinglePutClaims{}, ErrInvalidSignature
	}
	if !s.verifyMAC(singlePutCanonical(claims), q.Get("X-Media-Sig")) {
		return SinglePutClaims{}, ErrInvalidSignature
	}
	if now.UTC().Unix() > claims.ExpiresAt {
		return SinglePutClaims{}, ErrExpiredSignature
	}
	return claims, nil
}

type PartPutClaims struct {
	Key              string
	ProviderUploadID string
	PartNumber       int
	SizeBytes        int64
	ExpiresAt        int64
}

func (s *Signer) SignPartPut(c PartPutClaims) url.Values {
	q := url.Values{}
	q.Set("uploadId", c.ProviderUploadID)
	q.Set("partNumber", strconv.Itoa(c.PartNumber))
	q.Set("X-Media-Alg", signatureAlgorithm)
	q.Set("X-Media-Size", strconv.FormatInt(c.SizeBytes, 10))
	q.Set("X-Media-Expires", strconv.FormatInt(c.ExpiresAt, 10))
	q.Set("X-Media-Sig", s.mac(partPutCanonical(c)))
	return q
}

func (s *Signer) VerifyPartPut(key string, q url.Values, now time.Time) (PartPutClaims, error) {
	if q.Get("X-Media-Alg") != signatureAlgorithm {
		return PartPutClaims{}, ErrInvalidSignature
	}
	partNum, err := strconv.Atoi(q.Get("partNumber"))
	if err != nil || partNum < 1 || partNum > 10000 {
		return PartPutClaims{}, ErrInvalidSignature
	}
	sizeBytes, err := strconv.ParseInt(q.Get("X-Media-Size"), 10, 64)
	if err != nil || sizeBytes <= 0 {
		return PartPutClaims{}, ErrInvalidSignature
	}
	expiresAt, err := strconv.ParseInt(q.Get("X-Media-Expires"), 10, 64)
	if err != nil || expiresAt <= 0 {
		return PartPutClaims{}, ErrInvalidSignature
	}
	claims := PartPutClaims{
		Key:              key,
		ProviderUploadID: q.Get("uploadId"),
		PartNumber:       partNum,
		SizeBytes:        sizeBytes,
		ExpiresAt:        expiresAt,
	}
	if claims.ProviderUploadID == "" {
		return PartPutClaims{}, ErrInvalidSignature
	}
	if !s.verifyMAC(partPutCanonical(claims), q.Get("X-Media-Sig")) {
		return PartPutClaims{}, ErrInvalidSignature
	}
	if now.UTC().Unix() > claims.ExpiresAt {
		return PartPutClaims{}, ErrExpiredSignature
	}
	return claims, nil
}

type ReadClaims struct {
	Key                string
	ContentDisposition string
	ExpiresAt          int64
}

func (s *Signer) SignRead(c ReadClaims) url.Values {
	q := url.Values{}
	if c.ContentDisposition != "" {
		q.Set("X-Media-Read-Disp", c.ContentDisposition)
	}
	q.Set("X-Media-Read-Expires", strconv.FormatInt(c.ExpiresAt, 10))
	q.Set("X-Media-Read-Sig", s.mac(readCanonical(c)))
	return q
}

func (s *Signer) VerifyRead(key string, q url.Values, now time.Time) (ReadClaims, error) {
	expiresAt, err := strconv.ParseInt(q.Get("X-Media-Read-Expires"), 10, 64)
	if err != nil || expiresAt <= 0 {
		return ReadClaims{}, ErrInvalidSignature
	}
	claims := ReadClaims{
		Key:                key,
		ContentDisposition: q.Get("X-Media-Read-Disp"),
		ExpiresAt:          expiresAt,
	}
	if !s.verifyMAC(readCanonical(claims), q.Get("X-Media-Read-Sig")) {
		return ReadClaims{}, ErrInvalidSignature
	}
	if now.UTC().Unix() > claims.ExpiresAt {
		return ReadClaims{}, ErrExpiredSignature
	}
	return claims, nil
}

func (s *Signer) mac(payload string) string {
	m := hmac.New(sha256.New, s.secret)
	_, _ = m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Signer) verifyMAC(payload, sigHex string) bool {
	if len(sigHex) != sha256.Size*2 {
		return false
	}
	provided, err := hex.DecodeString(strings.ToLower(sigHex))
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, s.secret)
	_, _ = m.Write([]byte(payload))
	expected := m.Sum(nil)
	return hmac.Equal(provided, expected)
}

func singlePutCanonical(c SinglePutClaims) string {
	return fmt.Sprintf("single_put\n%s\n%s\n%s\n%d\n%s\n%s\n%d",
		c.Key, c.UploadID, c.ItemID, c.SizeBytes, c.ContentType, c.ContentDisposition, c.ExpiresAt)
}

func partPutCanonical(c PartPutClaims) string {
	return fmt.Sprintf("part_put\n%s\n%s\n%d\n%d\n%d",
		c.Key, c.ProviderUploadID, c.PartNumber, c.SizeBytes, c.ExpiresAt)
}

func readCanonical(c ReadClaims) string {
	return fmt.Sprintf("read\n%s\n%s\n%d", c.Key, c.ContentDisposition, c.ExpiresAt)
}
