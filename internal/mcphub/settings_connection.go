package mcphub

// VendorConnection is how the Hub reaches one vendor, as the settings page sees it: the base URL,
// and whether the key and each custom header are set. Vision, each image vendor and the video
// vendor share it; each adds the protocol it speaks and its own fields.
type VendorConnection struct {
	BaseURL string                 `json:"baseUrl"`
	APIKey  SecretState            `json:"apiKey"`
	Headers map[string]SecretState `json:"headers"`
}

func vendorConnectionOf(baseURL, apiKey string, headers map[string]string) VendorConnection {
	return VendorConnection{BaseURL: baseURL, APIKey: SecretState{Set: apiKey != ""}, Headers: HeaderStates(headers)}
}

// VendorConnectionUpdate replaces a vendor's base URL and says what to do with its key and with
// each custom header. Headers is the whole header set; see applyHeaders.
type VendorConnectionUpdate struct {
	BaseURL string                  `json:"baseUrl"`
	APIKey  SecretIntent            `json:"apiKey"`
	Headers map[string]SecretIntent `json:"headers"`
}

// secrets applies the update's intents to the stored key and headers. label names the vendor in
// errors.
func (update VendorConnectionUpdate) secrets(apiKey string, headers map[string]string, label string) (string, map[string]string, error) {
	nextKey, err := applySecret(apiKey, update.APIKey, label+" apiKey")
	if err != nil {
		return "", nil, err
	}
	nextHeaders, err := applyHeaders(headers, update.Headers, label)
	if err != nil {
		return "", nil, err
	}
	return nextKey, nextHeaders, nil
}
