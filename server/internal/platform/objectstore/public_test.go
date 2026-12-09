package objectstore

import "testing"

func TestRewrite(t *testing.T) {
	cases := []struct{ raw, inner, public, want string }{
		{"http://seaweedfs:8333/b/k?X-Amz-Signature=1", "http://seaweedfs:8333", "http://localhost:8080/s3", "http://localhost:8080/s3/b/k?X-Amz-Signature=1"},
		{"http://seaweedfs:8333/b/k", "http://seaweedfs:8333/", "https://work.example.com/s3/", "https://work.example.com/s3/b/k"},
		{"http://seaweedfs:83330/b/k", "http://seaweedfs:8333", "http://localhost:8080/s3", "http://seaweedfs:83330/b/k"},
		{"https://bucket.s3.example.com/k", "http://seaweedfs:8333", "http://localhost:8080/s3", "https://bucket.s3.example.com/k"},
		{"http://seaweedfs:8333/b/k", "http://seaweedfs:8333", "", "http://seaweedfs:8333/b/k"},
	}
	for _, c := range cases {
		if got := rewrite(c.raw, c.inner, c.public); got != c.want {
			t.Errorf("rewrite(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}
