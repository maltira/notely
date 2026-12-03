package useragent

import "testing"

func TestParseDeviceName(t *testing.T) {
	tests := []struct {
		ua   string
		want string
	}{
		{
			ua:   "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
			want: "Chrome on Linux",
		},
		{
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1",
			want: "Safari on iPhone",
		},
		{
			ua:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:132.0) Gecko/20100101 Firefox/132.0",
			want: "Firefox on Windows",
		},
		{
			ua:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
			want: "Edge on macOS",
		},
		{
			ua:   "curl/8.18.0",
			want: "curl",
		},
		{
			ua:   "",
			want: "Unknown device",
		},
	}

	for _, tc := range tests {
		if got := ParseDeviceName(tc.ua); got != tc.want {
			t.Errorf("ParseDeviceName(%q) = %q, want %q", tc.ua, got, tc.want)
		}
	}
}
