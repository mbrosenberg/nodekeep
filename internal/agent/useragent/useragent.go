// Package useragent says in words what a browser says about itself.
package useragent

import "strings"

// sign is a part of the text of a browser, and what it means.
type sign struct{ part, name string }

var (
	// Most browsers also name those that they descend from, so the more special ones come first.
	browsers = []sign{
		{"Edg/", "Edge"}, {"EdgA/", "Edge"}, {"EdgiOS/", "Edge"}, {"OPR/", "Opera"}, {"OPT/", "Opera"}, {"SamsungBrowser/", "Samsung Internet"}, {"Vivaldi/", "Vivaldi"},
		{"DuckDuckGo/", "DuckDuckGo"}, {"Ddg/", "DuckDuckGo"}, {"FxiOS/", "Firefox"}, {"Firefox/", "Firefox"}, {"CriOS/", "Chrome"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"},
	}
	// A phone with Android also names Linux, and an iPhone also names macOS.
	systems = []sign{
		{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows"}, {"CrOS", "ChromeOS"}, {"Macintosh", "macOS"}, {"Linux", "Linux"},
	}
)

func find(text string, signs []sign) string {
	for _, sign := range signs {
		if strings.Contains(text, sign.part) {
			return sign.name
		}
	}
	return ""
}

// Words returns for example "Firefox on Windows", or nothing if the text does not say it. Anybody
// can send any text, so nothing of it is in the result.
func Words(text string) string {
	browser, system := find(text, browsers), find(text, systems)
	switch {
	case system == "":
		return browser
	case browser == "":
		return "A browser on " + system
	}
	return browser + " on " + system
}
