package server

import (
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/store"
)

// PairingOfferEndpoint is one enabled endpoint's self-contained Pairing link.
type PairingOfferEndpoint struct {
	EndpointID string `json:"endpointId"`
	Label      string `json:"label"`
	Address    string `json:"address"`
	UseTLS     bool   `json:"useTls"`
	URL        string `json:"url"`
}

type PairingOfferBuildInput struct {
	Identity   PairingOfferIdentity
	AppBaseURL string
	Endpoints  []store.RelayEndpoint
}

// BuildPairingOffers builds one Pairing link per enabled endpoint, in configured order. The daemon
// RPC and `byspace pair` offline minting both use it so the two never assemble different links.
func BuildPairingOffers(input PairingOfferBuildInput) ([]PairingOfferEndpoint, error) {
	offers := make([]PairingOfferEndpoint, 0, len(input.Endpoints))
	for _, endpoint := range input.Endpoints {
		if !endpoint.Enabled {
			continue
		}
		if strings.TrimSpace(endpoint.Address) == "" {
			return nil, fmt.Errorf("relay endpoint %q has no address", endpoint.ID)
		}
		url, err := BuildPairingOfferURLForHome(input.Identity, PairingOfferTarget{
			RelayEndpoint: endpoint.Address,
			UseTLS:        endpoint.UseTLS,
			AppBaseURL:    input.AppBaseURL,
			Label:         endpoint.Label,
		})
		if err != nil {
			return nil, fmt.Errorf("relay endpoint %q: %w", endpoint.ID, err)
		}
		offers = append(offers, PairingOfferEndpoint{
			EndpointID: endpoint.ID,
			Label:      endpoint.Label,
			Address:    endpoint.Address,
			UseTLS:     endpoint.UseTLS,
			URL:        url,
		})
	}
	return offers, nil
}
