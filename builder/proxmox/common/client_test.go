// Copyright IBM Corp. 2019, 2025
// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	"github.com/Telmate/proxmox-api-go/proxmox"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenAuth(t *testing.T) {
	mockAPI := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "PVEAPIToken=dummy@vmhost!test-token=ac5293bf-15e2-477f-b04c-a6dfa7a46b80" {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
	}))
	defer mockAPI.Close()

	pmURL, _ := url.Parse(mockAPI.URL)
	config := Config{
		proxmoxURL:         pmURL,
		SkipCertValidation: false,
		Username:           "dummy@vmhost!test-token",
		Password:           "not-used",
		Token:              "ac5293bf-15e2-477f-b04c-a6dfa7a46b80",
	}

	ctx := context.Background()
	client, err := newProxmoxClient(ctx, config)
	require.NoError(t, err)

	ref := proxmox.NewVmRef(110)
	ref.SetNode("node1")
	ref.SetVmType(proxmox.GuestQemu)
	err = client.Sendkey(ctx, ref, "ping")
	require.NoError(t, err)
}

func TestLogin(t *testing.T) {
	mockAPI := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// mock ticketing api
		if req.Method == http.MethodPost && req.URL.Path == "/access/ticket" {
			body, _ := io.ReadAll(req.Body)
			values, _ := url.ParseQuery(string(body))
			user := values.Get("username")
			pass := values.Get("password")
			if user != "dummy@vmhost" || pass != "correct-horse-battery-staple" {
				rw.WriteHeader(http.StatusUnauthorized)
				return
			}

			_ = json.NewEncoder(rw).Encode(map[string]interface{}{
				"data": map[string]string{
					"username":            user,
					"ticket":              "dummy-ticket",
					"CSRFPreventionToken": "random-token",
				},
			})
			return
		}

		// validate ticket
		if req.Header["Authorization"][0] != "PVEAuthCookie=dummy-ticket" {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
	}))
	defer mockAPI.Close()

	pmURL, _ := url.Parse(mockAPI.URL)
	config := Config{
		proxmoxURL:         pmURL,
		SkipCertValidation: false,
		Username:           "dummy@vmhost",
		Password:           "correct-horse-battery-staple",
		Token:              "",
	}
	ctx := context.Background()
	client, err := newProxmoxClient(ctx, config)
	require.NoError(t, err)

	ref := proxmox.NewVmRef(110)
	ref.SetNode("node1")
	ref.SetVmType(proxmox.GuestQemu)
	err = client.Sendkey(ctx, ref, "ping")
	require.NoError(t, err)
}

func TestDebugWriter(t *testing.T) {
	assert.Nil(t, debugWriter(false))
	assert.NotNil(t, debugWriter(true))
}

func TestLoggerRedactsPassword(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	_, err := (&logger{}).Write([]byte("username=root%40pam&password=s3cret&otp="))
	require.NoError(t, err)
	assert.Contains(t, buf.String(), "password=<redacted>&otp=")
	assert.NotContains(t, buf.String(), "s3cret")
}
