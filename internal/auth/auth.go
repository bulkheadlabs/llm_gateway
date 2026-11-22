// Package auth authenticates clients by gateway-issued virtual keys.
package auth

import (
	"fmt"
	"net/http"

	"github.com/bulkheadlabs/guardkit/tokenauth"

	"github.com/bulkheadlabs/llm_gateway/internal/config"
)

// Keys looks up virtual keys in constant time: only each key's SHA-256 is
// kept, and every entry is compared on each lookup.
type Keys = tokenauth.Set[*config.VirtualKey]

// NewKeys indexes the virtual keys of a validated config. config.Validate
// rejects empty and duplicate keys, so an error here is a programming error
// and panics (naming the key, never its token).
func NewKeys(keys []config.VirtualKey) *Keys {
	k := &Keys{}
	for i := range keys {
		if err := k.Add(keys[i].Key, &keys[i]); err != nil {
			panic(fmt.Sprintf("auth: virtual key %q: %v", keys[i].Name, err))
		}
	}
	return k
}

// BearerToken extracts the token from an `Authorization: Bearer <token>` header.
func BearerToken(r *http.Request) (string, bool) {
	return tokenauth.BearerToken(r.Header.Get("Authorization"))
}
