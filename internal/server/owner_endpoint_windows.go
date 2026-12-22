//go:build windows

package server

import (
	"crypto/rand"
	"encoding/hex"
)

func resolveOwnerEndpoint(_ string) (ownerEndpointSpec, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return ownerEndpointSpec{}, err
	}
	return ownerEndpointSpec{
		endpoint: `\\.\pipe\byspace-owner-` + hex.EncodeToString(buf),
	}, nil
}
