//go:build leakpokdev

package config

// Build de développement : go build -tags leakpokdev. Accepte un serveur HTTPS autre que
// leakpok.com (préproduction). Les releases ne sont jamais construites avec ce tag.
func init() { allowOtherHosts = true }
