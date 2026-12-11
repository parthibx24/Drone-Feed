package gateway

import (
	"net/http/httptest"
	"testing"
)

const goodLinkToken = "0123456789abcdef0123456789"

func TestLinkConfig(t *testing.T) {
	cfg, err := loadYAML(t, "drones: [{id: g12, link: {token: "+goodLinkToken+", video: 'mediamtx:8554'}}]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Drones[0].MAVLink; got != LinkEndpoint {
		t.Fatalf("mavlink = %q, want %q (implied by link)", got, LinkEndpoint)
	}
	for name, body := range map[string]string{
		"link without token":    "drones: [{id: g12, link: {video: 'm:1'}}]\n",
		"short token":           "drones: [{id: g12, link: {token: short}}]\n",
		"token from unset var":  "drones: [{id: g12, link: {token: '${NOT_SET_ANYWHERE}'}}]\n",
		"mavlink link, no link": "drones: [{id: g12, mavlink: link}]\n",
		"link with tcp mavlink": "drones: [{id: g12, mavlink: 'tcp:h:1', link: {token: " + goodLinkToken + "}}]\n",
		"same as an API token": "tokens: [{name: x, token: " + goodLinkToken + ", role: viewer}]\n" +
			"drones: [{id: g12, link: {token: " + goodLinkToken + "}}]\n",
	} {
		if _, err := loadYAML(t, body); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestLinkAuthorized(t *testing.T) {
	lc := &LinkConfig{Token: goodLinkToken}
	for header, want := range map[string]bool{
		"Bearer " + goodLinkToken:       true,
		"Bearer " + goodLinkToken + "x": false,
		goodLinkToken:                   false,
		"Bearer ":                       false,
		"":                              false,
	} {
		r := httptest.NewRequest("GET", "/api/v1/link/g12/mavlink", nil)
		if header != "" {
			r.Header.Set("Authorization", header)
		}
		if got := linkAuthorized(r, lc); got != want {
			t.Errorf("Authorization %q: got %v, want %v", header, got, want)
		}
	}
}
