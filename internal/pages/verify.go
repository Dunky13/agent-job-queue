package pages

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/Dunky13/agent-job-queue/internal/backend"
)

// loadPublicKey reads the one-line base64 public key the app trusts.
func loadPublicKey(path string) (ed25519.PublicKey, error) {
	body, err := boundedFile(path, 256)
	if err != nil {
		return nil, errors.New("The Sparkle public key file " + path + " is missing or unreadable. " + docsPointer)
	}
	text := strings.TrimSpace(string(body))
	key, err := base64.StdEncoding.DecodeString(text)
	if err != nil || strings.ContainsAny(text, "\r\n") || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("The Sparkle public key file " + path + " must hold one base64 line with a 32-byte EdDSA key. " + docsPointer)
	}
	return ed25519.PublicKey(key), nil
}

// verifySignatures proves the app, which trusts only this public key, accepts
// both the enclosure signature over the exact ZIP and the feed signature.
func verifySignatures(key ed25519.PublicKey, archive, signedFeed []byte) error {
	if len(key) != ed25519.PublicKeySize {
		return errors.New("The Sparkle public key is not loaded")
	}
	item, _, err := parseFeed(signedFeed)
	if err != nil {
		return err
	}
	archiveSignature, err := base64.StdEncoding.DecodeString(item.Enclosure.Signature)
	if err != nil || !ed25519.Verify(key, archive, archiveSignature) {
		return errors.New("The archive signature does not verify against the Sparkle public key; SPARKLE_ED_PRIVATE_KEY may not match it. " + docsPointer)
	}
	if _, err := backend.VerifyFeedSignature(key, signedFeed); errors.Is(err, backend.ErrFeedSignatureMismatch) {
		return errors.New(err.Error() + "; SPARKLE_ED_PRIVATE_KEY may not match it. " + docsPointer)
	} else if err != nil {
		return err
	}
	return nil
}
