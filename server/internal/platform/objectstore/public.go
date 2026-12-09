// Package objectstore maps presigned object-storage URLs to the address
// browsers use.
//
// JClaw signs S3 URLs against the internal endpoint (FILE_SERVICE_S3_ENDPOINT,
// for example http://seaweedfs:8333). Browsers cannot reach that host, so
// URLs handed to them are rewritten to FILE_SERVICE_S3_PUBLIC_URL (for
// example https://work.example.com/s3). The reverse proxy strips the path
// prefix and forwards with the internal Host header, so the signature stays
// valid.
package objectstore

import (
	"os"
	"strings"
)

// PublicURL rewrites raw to the public object-storage address when raw
// points at the internal endpoint and a public URL is configured. Other
// URLs are returned unchanged.
func PublicURL(raw string) string {
	return rewrite(raw, os.Getenv("FILE_SERVICE_S3_ENDPOINT"), os.Getenv("FILE_SERVICE_S3_PUBLIC_URL"))
}

func rewrite(raw, internal, public string) string {
	internal = strings.TrimRight(strings.TrimSpace(internal), "/")
	public = strings.TrimRight(strings.TrimSpace(public), "/")
	if internal == "" || public == "" || internal == public {
		return raw
	}
	if raw == internal || strings.HasPrefix(raw, internal+"/") || strings.HasPrefix(raw, internal+"?") {
		return public + strings.TrimPrefix(raw, internal)
	}
	return raw
}
