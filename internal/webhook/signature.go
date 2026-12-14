package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader carries "t=<unix ms>,s=<base64 HMAC-SHA256>".
const SignatureHeader = "X-Knock-Signature"

var (
	ErrMalformedSignature = errors.New("malformed signature header")
	ErrInvalidSignature   = errors.New("signature does not match")
	ErrStaleSignature     = errors.New("signature timestamp outside tolerance")
)

// Verify checks a Knock webhook signature over the raw request body. Knock
// follows Stripe's scheme, except the timestamp is in milliseconds.
func Verify(secret, header string, body []byte, now time.Time, tolerance time.Duration) error {
	timestamp, signature, err := parseSignatureHeader(header)
	if err != nil {
		return err
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return ErrInvalidSignature
	}

	millis, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return ErrMalformedSignature
	}

	// Checked after the signature so an unsigned request cannot probe the clock.
	if age := now.Sub(time.UnixMilli(millis)); age > tolerance || age < -tolerance {
		return ErrStaleSignature
	}

	return nil
}

// SignatureTime returns the timestamp a signature header claims. It is only
// trustworthy once Verify has matched the signature.
func SignatureTime(header string) (time.Time, bool) {
	timestamp, _, err := parseSignatureHeader(header)
	if err != nil {
		return time.Time{}, false
	}

	millis, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return time.Time{}, false
	}

	return time.UnixMilli(millis), true
}

func parseSignatureHeader(header string) (timestamp, signature string, err error) {
	for _, part := range strings.Split(header, ",") {
		key, value, found := strings.Cut(strings.TrimSpace(part), "=")
		if !found {
			continue
		}

		switch key {
		case "t":
			timestamp = value
		case "s":
			signature = value
		}
	}

	if timestamp == "" || signature == "" {
		return "", "", ErrMalformedSignature
	}

	return timestamp, signature, nil
}
