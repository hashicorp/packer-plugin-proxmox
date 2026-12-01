// Copyright IBM Corp. 2019, 2025
// SPDX-License-Identifier: MPL-2.0

package proxmox

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"regexp"
	"strings"

	"github.com/Telmate/proxmox-api-go/proxmox"
)

func newProxmoxClient(ctx context.Context, config Config) (*proxmox.Client, error) {
	tlsConfig := &tls.Config{
		InsecureSkipVerify: config.SkipCertValidation,
	}

	client, err := proxmox.NewClient(strings.TrimSuffix(config.proxmoxURL.String(), "/"), nil, "", tlsConfig, "", int(config.TaskTimeout.Seconds()), debugWriter(config.PackerDebug))
	if err != nil {
		return nil, err
	}

	if config.Token != "" {
		// configure token auth
		log.Print("using token auth")
		var token proxmox.ApiToken
		if err = token.Parse(config.Username + "=" + config.Token); err != nil {
			return nil, err
		}
		client.SetAPIToken(token)
	} else {
		// fallback to login if not using tokens
		log.Print("using password auth")
		err = client.Login(ctx, config.Username, config.Password, "")
		if err != nil {
			return nil, err
		}
	}

	return client, nil
}

// debugWriter returns an untyped nil when debug is off. proxmox-api-go checks the writer against nil, and a typed nil
// pointer would turn on its request dumper, which sends empty POST bodies chunked; Proxmox answers those with 501.
func debugWriter(debug bool) io.Writer {
	if !debug {
		return nil
	}
	return &logger{}
}

// The request dump contains the login body, so the password is redacted before it reaches the log.
var passwordParam = regexp.MustCompile(`(password=)[^&\s]*`)

type logger struct{}

func (*logger) Write(data []byte) (n int, err error) {
	log.Println(passwordParam.ReplaceAllString(string(data), "${1}<redacted>"))
	return len(data), nil
}
