package useragent

import "strings"

// ParseDeviceName извлекает человекочитаемое название браузера и ОС из User-Agent.
func ParseDeviceName(ua string) string {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return "Unknown device"
	}

	lower := strings.ToLower(ua)
	browser := detectBrowser(lower)
	osName := detectOS(lower)

	switch {
	case browser != "" && osName != "":
		return browser + " on " + osName
	case browser != "":
		return browser
	case osName != "":
		return osName
	default:
		return "Unknown device"
	}
}

func detectBrowser(lower string) string {
	switch {
	case strings.Contains(lower, "edg/") || strings.Contains(lower, "edga/") || strings.Contains(lower, "edgios/"):
		return "Edge"
	case strings.Contains(lower, "opr/") || strings.Contains(lower, "opera"):
		return "Opera"
	case strings.Contains(lower, "yabrowser"):
		return "Yandex Browser"
	case strings.Contains(lower, "firefox/") || strings.Contains(lower, "fxios/"):
		return "Firefox"
	case strings.Contains(lower, "chrome/") || strings.Contains(lower, "crios/"):
		return "Chrome"
	case strings.Contains(lower, "safari/"):
		return "Safari"
	case strings.Contains(lower, "curl/"):
		return "curl"
	case strings.Contains(lower, "postman"):
		return "Postman"
	default:
		return ""
	}
}

func detectOS(lower string) string {
	switch {
	case strings.Contains(lower, "iphone"):
		return "iPhone"
	case strings.Contains(lower, "ipad"):
		return "iPad"
	case strings.Contains(lower, "android"):
		return "Android"
	case strings.Contains(lower, "windows"):
		return "Windows"
	case strings.Contains(lower, "mac os x") || strings.Contains(lower, "macintosh"):
		return "macOS"
	case strings.Contains(lower, "linux"):
		return "Linux"
	default:
		return ""
	}
}
