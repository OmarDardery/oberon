package installer

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Language is a language and country, with the keyboard most people there use.
type Language struct {
	Locale string `json:"locale"`
	// Name is in the language itself, so that everyone finds their own.
	Name     string `json:"name"`
	English  string `json:"english"`
	Country  string `json:"country"` // ISO 3166
	Keyboard string `json:"keyboard"`
}

// Languages are offered in this order. Any other locale can be set in
// configuration.nix later.
var Languages = []Language{
	{"en_US.UTF-8", "English (United States)", "English", "US", "us"},
	{"en_GB.UTF-8", "English (United Kingdom)", "English", "GB", "gb"},
	{"en_AU.UTF-8", "English (Australia)", "English", "AU", "us"},
	{"en_CA.UTF-8", "English (Canada)", "English", "CA", "us"},
	{"en_IN", "English (India)", "English", "IN", "us"},
	{"ar_EG.UTF-8", "العربية (مصر)", "Arabic Egypt", "EG", "eg"},
	{"ar_SA.UTF-8", "العربية (السعودية)", "Arabic Saudi Arabia", "SA", "ara"},
	{"ar_AE.UTF-8", "العربية (الإمارات)", "Arabic Emirates", "AE", "ara"},
	{"ar_MA.UTF-8", "العربية (المغرب)", "Arabic Morocco", "MA", "ma"},
	{"bn_BD", "বাংলা", "Bengali Bangladesh", "BD", "bd"},
	{"bg_BG.UTF-8", "Български", "Bulgarian", "BG", "bg"},
	{"ca_ES.UTF-8", "Català", "Catalan", "ES", "es"},
	{"zh_CN.UTF-8", "简体中文", "Chinese Simplified", "CN", "cn"},
	{"zh_TW.UTF-8", "繁體中文", "Chinese Traditional Taiwan", "TW", "tw"},
	{"hr_HR.UTF-8", "Hrvatski", "Croatian", "HR", "hr"},
	{"cs_CZ.UTF-8", "Čeština", "Czech", "CZ", "cz"},
	{"da_DK.UTF-8", "Dansk", "Danish", "DK", "dk"},
	{"nl_NL.UTF-8", "Nederlands", "Dutch", "NL", "us"},
	{"nl_BE.UTF-8", "Nederlands (België)", "Dutch Belgium", "BE", "be"},
	{"et_EE.UTF-8", "Eesti", "Estonian", "EE", "ee"},
	{"fi_FI.UTF-8", "Suomi", "Finnish", "FI", "fi"},
	{"fr_FR.UTF-8", "Français", "French", "FR", "fr"},
	{"fr_BE.UTF-8", "Français (Belgique)", "French Belgium", "BE", "be"},
	{"fr_CA.UTF-8", "Français (Canada)", "French Canada", "CA", "ca"},
	{"fr_CH.UTF-8", "Français (Suisse)", "French Switzerland", "CH", "ch"},
	{"de_DE.UTF-8", "Deutsch", "German", "DE", "de"},
	{"de_AT.UTF-8", "Deutsch (Österreich)", "German Austria", "AT", "at"},
	{"de_CH.UTF-8", "Deutsch (Schweiz)", "German Switzerland", "CH", "ch"},
	{"el_GR.UTF-8", "Ελληνικά", "Greek", "GR", "gr"},
	{"he_IL.UTF-8", "עברית", "Hebrew", "IL", "il"},
	{"hi_IN", "हिन्दी", "Hindi", "IN", "in"},
	{"hu_HU.UTF-8", "Magyar", "Hungarian", "HU", "hu"},
	{"id_ID.UTF-8", "Bahasa Indonesia", "Indonesian", "ID", "us"},
	{"it_IT.UTF-8", "Italiano", "Italian", "IT", "it"},
	{"ja_JP.UTF-8", "日本語", "Japanese", "JP", "jp"},
	{"ko_KR.UTF-8", "한국어", "Korean", "KR", "kr"},
	{"lv_LV.UTF-8", "Latviešu", "Latvian", "LV", "lv"},
	{"lt_LT.UTF-8", "Lietuvių", "Lithuanian", "LT", "lt"},
	{"nb_NO.UTF-8", "Norsk bokmål", "Norwegian", "NO", "no"},
	{"fa_IR", "فارسی", "Persian", "IR", "ir"},
	{"pl_PL.UTF-8", "Polski", "Polish", "PL", "pl"},
	{"pt_BR.UTF-8", "Português (Brasil)", "Portuguese Brazil", "BR", "br"},
	{"pt_PT.UTF-8", "Português (Portugal)", "Portuguese", "PT", "pt"},
	{"ro_RO.UTF-8", "Română", "Romanian", "RO", "ro"},
	{"ru_RU.UTF-8", "Русский", "Russian", "RU", "ru"},
	{"sr_RS", "Српски", "Serbian", "RS", "rs"},
	{"sk_SK.UTF-8", "Slovenčina", "Slovak", "SK", "sk"},
	{"sl_SI.UTF-8", "Slovenščina", "Slovenian", "SI", "si"},
	{"es_ES.UTF-8", "Español (España)", "Spanish", "ES", "es"},
	{"es_MX.UTF-8", "Español (México)", "Spanish Mexico", "MX", "latam"},
	{"es_AR.UTF-8", "Español (Argentina)", "Spanish Argentina", "AR", "latam"},
	{"es_CO.UTF-8", "Español (Colombia)", "Spanish Colombia", "CO", "latam"},
	{"sv_SE.UTF-8", "Svenska", "Swedish", "SE", "se"},
	{"th_TH.UTF-8", "ไทย", "Thai", "TH", "th"},
	{"tr_TR.UTF-8", "Türkçe", "Turkish", "TR", "tr"},
	{"uk_UA.UTF-8", "Українська", "Ukrainian", "UA", "ua"},
	{"ur_PK", "اردو", "Urdu", "PK", "pk"},
	{"vi_VN", "Tiếng Việt", "Vietnamese", "VN", "us"},
}

// Choice is an entry in a list.
type Choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Country helps to preselect a time zone.
	Country string `json:"country,omitempty"`
}

// notLatin are layouts that can't type a host name or a command. They come
// second, after English, and Alt+Shift switches.
var notLatin = map[string]bool{}

func init() {
	for _, l := range strings.Fields("ara eg iq ma sy dz af am bd bg by cn et ge gr il in ir kg kh kz la lk mk mm mn mv np pk rs ru th tj ua uz") {
		notLatin[l] = true
	}
}

// layout is what a keyboard choice means for XKB.
func layout(keyboard string) (layouts, options string) {
	if notLatin[keyboard] {
		return "us," + keyboard, "grp:alt_shift_toggle"
	}
	return keyboard, ""
}

// keyboards reads the layouts XKB knows.
func keyboards(xkb string) ([]Choice, error) {
	f, err := os.Open(filepath.Join(xkb, "rules", "base.lst"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Choice
	in := false
	for s := bufio.NewScanner(f); s.Scan(); {
		l := s.Text()
		if strings.HasPrefix(l, "!") {
			in = strings.TrimSpace(strings.TrimPrefix(l, "!")) == "layout"
			continue
		}
		id, name, ok := strings.Cut(strings.TrimSpace(l), " ")
		if in && ok && id != "custom" {
			out = append(out, Choice{ID: id, Name: strings.TrimSpace(name)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// timezones reads the time zones with their country's name.
func timezones(zoneinfo string) ([]Choice, error) {
	countries := map[string]string{}
	err := eachLine(filepath.Join(zoneinfo, "iso3166.tab"), func(f []string) {
		if len(f) == 2 {
			countries[f[0]] = f[1]
		}
	})
	if err != nil {
		return nil, err
	}
	var out []Choice
	err = eachLine(filepath.Join(zoneinfo, "zone.tab"), func(f []string) {
		if len(f) < 3 {
			return
		}
		city := strings.ReplaceAll(f[2][strings.LastIndex(f[2], "/")+1:], "_", " ")
		out = append(out, Choice{ID: f[2], Name: city + ", " + countries[f[0]], Country: f[0]})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return append(out, Choice{ID: "UTC", Name: "UTC"}), err
}

func eachLine(path string, fn func([]string)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if l := s.Text(); l != "" && !strings.HasPrefix(l, "#") {
			fn(strings.Split(l, "\t"))
		}
	}
	return s.Err()
}
