// Package auth authenticates clients by gateway-issued virtual keys.
package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/velocebackend/llm_gateway/internal/config"
)

// Keys looks up virtual keys in constant time.
type Keys struct {
	entries []entry
}

type entry struct {
	hash [sha256.Size]byte
	key  *config.VirtualKey
}

// NewKeys indexes the configured virtual keys.
func NewKeys(keys []config.VirtualKey) *Keys {
	k := &Keys{entries: make([]entry, len(keys))}
	for i := range keys {
		k.entries[i] = entry{hash: sha256.Sum256([]byte(keys[i].Key)), key: &keys[i]}
	}
	return k
}

// Lookup returns the virtual key matching token. Every configured key is
// compared (over fixed-length hashes) so timing does not reveal which matched.
func (k *Keys) Lookup(token string) (*config.VirtualKey, bool) {
	h := sha256.Sum256([]byte(token))
	var found *config.VirtualKey
	for _, e := range k.entries {
		if subtle.ConstantTimeCompare(h[:], e.hash[:]) == 1 {
			found = e.key
		}
	}
	return found, found != nil
}

// BearerToken extracts the token from an `Authorization: Bearer <token>` header.
func BearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}
