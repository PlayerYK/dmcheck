package main

import (
	"encoding/json"
	"io/fs"
	"log"
	"os/exec"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

var allLangs = []string{"en", "zh", "ja", "ko", "es"}

var htmlLangMap = map[string]string{
	"en": "en",
	"zh": "zh-CN",
	"ja": "ja",
	"ko": "ko",
	"es": "es",
}

var langPages map[string][]byte
var faqPages map[string][]byte

var faqTranslationKeys = [][2]string{
	{"faqWhat", "faqWhatAnswer"},
	{"faqFree", "faqFreeAnswer"},
	{"faqUnknown", "faqUnknownAnswer"},
	{"faqAvailableReal", "faqAvailableRealAnswer"},
	{"faqPrices", "faqPricesAnswer"},
	{"faqTLDs", "faqTLDsAnswer1"},
	{"faqSource", "faqSourceAnswer"},
	{"faqCache", "faqCacheAnswer"},
	{"faqScreenshot", "faqScreenshotAnswer"},
	{"faqPrivacy", "faqPrivacyAnswer"},
	{"faqAPI", "faqAPIAnswer"},
}

// The playground reuses the same translated beta notice as the FAQ.
func buildLangPages(sfs fs.FS) map[string]string {
	notices := make(map[string]string)
	tpl, err := fs.ReadFile(sfs, "index.html")
	if err != nil {
		log.Fatalf("Cannot read embedded index.html: %v", err)
	}
	template := string(tpl)
	faqTpl, err := fs.ReadFile(sfs, "faq.html")
	if err != nil {
		log.Fatalf("Cannot read embedded faq.html: %v", err)
	}

	langPages = make(map[string][]byte, len(allLangs))
	faqPages = make(map[string][]byte, len(allLangs))
	for _, lang := range allLangs {
		data, err := fs.ReadFile(sfs, "lang/"+lang+".json")
		if err != nil {
			log.Printf("Warning: lang/%s.json not found, using template as-is", lang)
			langPages[lang] = tpl
			faqPages[lang] = faqTpl
			continue
		}
		var tr map[string]string
		if err := json.Unmarshal(data, &tr); err != nil {
			log.Printf("Warning: invalid lang/%s.json: %v", lang, err)
			langPages[lang] = tpl
			faqPages[lang] = faqTpl
			continue
		}
		page := renderTemplate(template, tr, lang)
		// Use the same answer in the visible FAQ and its JSON-LD.
		if beta := tr["faqAPIPrivateBetaAnswer"]; AppConfig.apiPrivateBeta() && beta != "" {
			tr["faqAPIAnswer"] = beta
			notices[lang] = beta
		}
		faqPage := renderFAQTemplate(string(faqTpl), tr, lang)
		if AppConfig.GAID != "" {
			page = injectGA(page, AppConfig.GAID)
		}
		langPages[lang] = []byte(page)
		faqPages[lang] = []byte(faqPage)
		log.Printf("Built %s page (%d bytes)", lang, len(langPages[lang]))
	}
	return notices
}

func injectGA(html, id string) string {
	snippet := "<script async src=\"https://www.googletagmanager.com/gtag/js?id=" + id + "\"></script>\n" +
		"<script>window.dataLayer=window.dataLayer||[];function gtag(){dataLayer.push(arguments);}" +
		"gtag('js',new Date());gtag('config','" + id + "');</script>\n"
	return strings.Replace(html, "</head>", snippet+"</head>", 1)
}

var (
	reHtmlLang   = regexp.MustCompile(`<html\s+lang="[^"]*"`)
	reLangOption = regexp.MustCompile(`(<option\s+value="([^"]+)")\s*selected?\s*`)
)

func renderTemplate(tpl string, tr map[string]string, lang string) string {
	result := replaceI18nAttrs(tpl, tr)
	result = replacePlaceholders(result, tr)
	result = replaceContentAttrs(result, tr)
	result = replaceSEOPlaceholders(result, lang)
	result = strings.ReplaceAll(result, "{{INSTANT_TLDS}}", escapeHTML(strings.Join(AppConfig.InstantTLDs, ",")))
	result = strings.ReplaceAll(result, "{{INSTANT_MODE}}", AppConfig.instantMode())
	result = strings.ReplaceAll(result, "{{MAX_SEARCH_TLDS}}", strconv.Itoa(maxSearchTLDs))

	if htmlLang, ok := htmlLangMap[lang]; ok {
		result = reHtmlLang.ReplaceAllString(result, `<html lang="`+htmlLang+`"`)
	}

	result = setSelectedLang(result, lang)
	return result
}

func replaceSEOPlaceholders(html, lang string) string {
	path := languageHomePath(lang)
	base := siteBaseURL()
	html = strings.ReplaceAll(html, "{{SITE_URL}}", escapeHTML(base))
	html = strings.ReplaceAll(html, "{{CANONICAL_URL}}", escapeHTML(base+path))
	// JSON-LD URLs already have quotes and literal path suffixes in the template.
	encoded, _ := json.Marshal(base)
	jsonBase := string(encoded[1 : len(encoded)-1])
	html = strings.ReplaceAll(html, "{{JSON_SITE_URL}}", jsonBase)
	html = strings.ReplaceAll(html, "{{JSON_CANONICAL_URL}}", jsonBase+path)
	html = strings.ReplaceAll(html, "{{APP_VERSION}}", appVersion())
	html = strings.ReplaceAll(html, "{{FAQ_URL}}", faqPath(lang))
	return html
}

func languageHomePath(lang string) string {
	if lang == "en" {
		return "/"
	}
	return "/" + lang + "/"
}

func faqPath(lang string) string {
	return languageHomePath(lang) + "faq.html"
}

func renderFAQTemplate(tpl string, tr map[string]string, lang string) string {
	page := renderTemplate(tpl, tr, lang)
	origin := siteBaseURL()
	var links, alternates strings.Builder
	labels := map[string]string{
		"en": "English", "zh": "中文", "ja": "日本語", "ko": "한국어", "es": "Español",
	}
	for _, target := range allLangs {
		code := htmlLangMap[target]
		links.WriteString(`<a href="` + faqPath(target) + `" lang="` + code + `" hreflang="` + code + `"`)
		if target == lang {
			links.WriteString(` aria-current="page"`)
		}
		links.WriteString(`>` + labels[target] + `</a>` + "\n")
		alternates.WriteString(`<link rel="alternate" hreflang="` + code + `" href="` + escapeHTML(origin+faqPath(target)) + `">` + "\n")
	}
	alternates.WriteString(`<link rel="alternate" hreflang="x-default" href="` + escapeHTML(origin+faqPath("en")) + `">`)
	return strings.NewReplacer(
		"{{FAQ_JSONLD}}", faqJSONLD(tr, lang),
		"{{FAQ_CANONICAL_URL}}", escapeHTML(origin+faqPath(lang)),
		"{{FAQ_HOME_PATH}}", languageHomePath(lang),
		"{{FAQ_LANG_LINKS}}", links.String(),
		"{{FAQ_HREFLANG_LINKS}}", alternates.String(),
	).Replace(page)
}

func faqJSONLD(tr map[string]string, lang string) string {
	type answer struct {
		Type string `json:"@type"`
		Text string `json:"text"`
	}
	type question struct {
		Type           string `json:"@type"`
		Name           string `json:"name"`
		AcceptedAnswer answer `json:"acceptedAnswer"`
	}
	data := struct {
		Context    string     `json:"@context"`
		Type       string     `json:"@type"`
		InLanguage string     `json:"inLanguage"`
		MainEntity []question `json:"mainEntity"`
	}{Context: "https://schema.org", Type: "FAQPage", InLanguage: htmlLangMap[lang]}
	for _, keys := range faqTranslationKeys {
		data.MainEntity = append(data.MainEntity, question{
			Type: "Question", Name: tr[keys[0]], AcceptedAnswer: answer{Type: "Answer", Text: tr[keys[1]]},
		})
	}
	// The structure contains only strings and slices, so Marshal cannot fail.
	// Its default HTML escaping also prevents translations from closing script.
	encoded, _ := json.Marshal(data)
	return string(encoded)
}

func appVersion() string {
	if AppConfig.AppVersion != "" {
		return AppConfig.AppVersion
	}

	if info, ok := debug.ReadBuildInfo(); ok {
		var revision, vcsTime, modified string
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.time":
				vcsTime = setting.Value
			case "vcs.modified":
				modified = setting.Value
			}
		}
		if revision != "" {
			if len(revision) > 7 {
				revision = revision[:7]
			}
			date := time.Now().Format("2006.01.02")
			if t, err := time.Parse(time.RFC3339, vcsTime); err == nil {
				date = t.Format("2006.01.02")
			}
			suffix := ""
			if modified == "true" {
				suffix = "-dirty"
			}
			return "v" + date + "-" + revision + suffix
		}
	}

	if revision := gitShortRevision(); revision != "" {
		suffix := ""
		if gitModified() {
			suffix = "-dirty"
		}
		return "v" + time.Now().Format("2006.01.02") + "-" + revision + suffix
	}

	return "v" + time.Now().Format("2006.01.02") + "-dev"
}

func gitShortRevision() string {
	out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitModified() bool {
	out, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) != ""
}

func replaceI18nAttrs(html string, tr map[string]string) string {
	const marker = `data-i18n="`
	var b strings.Builder
	b.Grow(len(html))
	pos := 0

	for {
		idx := strings.Index(html[pos:], marker)
		if idx < 0 {
			b.WriteString(html[pos:])
			break
		}
		idx += pos

		tagStart := strings.LastIndex(html[pos:idx], "<")
		if tagStart < 0 {
			b.WriteString(html[pos : idx+len(marker)])
			pos = idx + len(marker)
			continue
		}
		tagStart += pos

		keyStart := idx + len(marker)
		keyEnd := strings.Index(html[keyStart:], `"`)
		if keyEnd < 0 {
			b.WriteString(html[pos:keyStart])
			pos = keyStart
			continue
		}
		keyEnd += keyStart
		key := html[keyStart:keyEnd]

		tagClose := strings.Index(html[keyEnd:], ">")
		if tagClose < 0 {
			b.WriteString(html[pos:keyEnd])
			pos = keyEnd
			continue
		}
		afterOpen := keyEnd + tagClose + 1

		tagNameEnd := tagStart + 1
		for tagNameEnd < len(html) && html[tagNameEnd] != ' ' && html[tagNameEnd] != '>' && html[tagNameEnd] != '/' {
			tagNameEnd++
		}
		tagName := html[tagStart+1 : tagNameEnd]

		closeTag := "</" + tagName + ">"
		closeIdx := strings.Index(html[afterOpen:], closeTag)
		if closeIdx < 0 {
			b.WriteString(html[pos:afterOpen])
			pos = afterOpen
			continue
		}
		closeIdx += afterOpen

		val, ok := tr[key]
		if !ok {
			b.WriteString(html[pos : closeIdx+len(closeTag)])
			pos = closeIdx + len(closeTag)
			continue
		}

		b.WriteString(html[pos:afterOpen])
		b.WriteString(escapeHTML(val))
		b.WriteString(closeTag)
		pos = closeIdx + len(closeTag)
	}

	return b.String()
}

func replacePlaceholders(html string, tr map[string]string) string {
	const marker = `data-i18n-placeholder="`
	var b strings.Builder
	b.Grow(len(html))
	pos := 0

	for {
		idx := strings.Index(html[pos:], marker)
		if idx < 0 {
			b.WriteString(html[pos:])
			break
		}
		idx += pos

		keyStart := idx + len(marker)
		keyEnd := strings.Index(html[keyStart:], `"`)
		if keyEnd < 0 {
			b.WriteString(html[pos:keyStart])
			pos = keyStart
			continue
		}
		keyEnd += keyStart
		key := html[keyStart:keyEnd]

		val, ok := tr[key]
		if !ok {
			b.WriteString(html[pos : keyEnd+1])
			pos = keyEnd + 1
			continue
		}

		phMarker := `placeholder="`
		phIdx := strings.Index(html[keyEnd:], phMarker)
		if phIdx < 0 {
			b.WriteString(html[pos : keyEnd+1])
			pos = keyEnd + 1
			continue
		}
		phIdx += keyEnd
		phValStart := phIdx + len(phMarker)
		phValEnd := strings.Index(html[phValStart:], `"`)
		if phValEnd < 0 {
			b.WriteString(html[pos:phValStart])
			pos = phValStart
			continue
		}
		phValEnd += phValStart

		b.WriteString(html[pos:phValStart])
		b.WriteString(escapeHTML(val))
		pos = phValEnd
	}

	return b.String()
}

func replaceContentAttrs(html string, tr map[string]string) string {
	const marker = `data-i18n-content="`
	var b strings.Builder
	b.Grow(len(html))
	pos := 0

	for {
		idx := strings.Index(html[pos:], marker)
		if idx < 0 {
			b.WriteString(html[pos:])
			break
		}
		idx += pos

		keyStart := idx + len(marker)
		keyEnd := strings.Index(html[keyStart:], `"`)
		if keyEnd < 0 {
			b.WriteString(html[pos:keyStart])
			pos = keyStart
			continue
		}
		keyEnd += keyStart
		key := html[keyStart:keyEnd]

		val, ok := tr[key]
		if !ok {
			b.WriteString(html[pos : keyEnd+1])
			pos = keyEnd + 1
			continue
		}

		cMarker := `content="`
		cIdx := strings.Index(html[keyEnd:], cMarker)
		if cIdx < 0 {
			b.WriteString(html[pos : keyEnd+1])
			pos = keyEnd + 1
			continue
		}
		cIdx += keyEnd
		cValStart := cIdx + len(cMarker)
		cValEnd := strings.Index(html[cValStart:], `"`)
		if cValEnd < 0 {
			b.WriteString(html[pos:cValStart])
			pos = cValStart
			continue
		}
		cValEnd += cValStart

		b.WriteString(html[pos:cValStart])
		b.WriteString(escapeHTML(val))
		pos = cValEnd
	}

	return b.String()
}

func setSelectedLang(html string, lang string) string {
	const optTag = `<option value="`
	var b strings.Builder
	b.Grow(len(html))
	pos := 0

	for {
		idx := strings.Index(html[pos:], optTag)
		if idx < 0 {
			b.WriteString(html[pos:])
			break
		}
		idx += pos

		valStart := idx + len(optTag)
		valEnd := strings.Index(html[valStart:], `"`)
		if valEnd < 0 {
			b.WriteString(html[pos:valStart])
			pos = valStart
			continue
		}
		valEnd += valStart
		optVal := html[valStart:valEnd]

		closeAngle := strings.Index(html[valEnd:], ">")
		if closeAngle < 0 {
			b.WriteString(html[pos : valEnd+1])
			pos = valEnd + 1
			continue
		}
		closeAngle += valEnd

		between := html[valEnd+1 : closeAngle]
		between = strings.Replace(between, " selected", "", 1)

		b.WriteString(html[pos : valEnd+1])
		if optVal == lang {
			b.WriteString(" selected")
		}
		b.WriteString(between)
		pos = closeAngle
	}

	return b.String()
}

func escapeHTML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	return s
}
