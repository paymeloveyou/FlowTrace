package quota

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"flowtrace/internal/kernel"
)

// The clients of the proxy kernels keep, beside each subscription they
// fetched, what its server said was left of its plan: the numbers of its
// Subscription-Userinfo header, in a file of their own. Reading that file
// tells the plan of someone who set nothing up here.
//
// The files are the clients': they are opened to be read, never written,
// and what is read of them is the profile in use, by its name, and the four
// numbers. A profile's address holds its token: it is passed over where it
// stands, and is neither kept, shown nor logged.

// clientFileMost is how much of a client's file is read at the most: a
// larger one is none of the files looked for, and is left alone.
const clientFileMost = 2 << 20

// The folders a client's file is looked for under.
const (
	// inConfig is the directory of the user's settings (os.UserConfigDir).
	inConfig = iota
	// inLocal is the directory of what is the user's on this computer
	// alone: %LOCALAPPDATA% on Windows (os.UserCacheDir).
	inLocal
	// inProgram is the folder a running copy of the client's program is in,
	// and the one above it: a portable client keeps its data beside itself.
	inProgram
)

// clientPath is a place a client keeps its profiles in: a folder of the
// above, a path with slashes under it, and what reads the file there into
// the profiles in use that say something of a plan.
type clientPath struct {
	in   int
	path string
	read func(path string) []clientProfile
}

// clientFile is a client whose profiles are read: where it keeps them, of
// which each place that is there is read, the first going before the
// others; what the names of its programs hold, in lowercase letters and
// digits alone, to tell it runs; and what it was called before, under which
// what it said may have been kept.
type clientFile struct {
	client   string
	paths    []clientPath
	programs []string
	formerly []string
}

// clientFiles are the clients whose profiles are read, in the order their
// subscriptions are listed in. Where a client keeps its files elsewhere on
// Windows than on other systems, both places are looked in.
var clientFiles = []clientFile{
	{client: "Sparkle", programs: []string{"sparkle"},
		paths: []clientPath{{inConfig, "sparkle/profile.yaml", yamlFile}}},
	{client: "Clash Party", programs: []string{"clashparty", "mihomoparty"}, formerly: []string{"Mihomo Party"},
		paths: []clientPath{{inConfig, "mihomo-party/profile.yaml", yamlFile}}},
	{client: "Clash Verge Rev", programs: []string{"clashverge", "vergemihomo"},
		paths: []clientPath{{inConfig, "io.github.clash-verge-rev.clash-verge-rev/profiles.yaml", yamlFile}}},
	{client: "Clash Nyanpasu", programs: []string{"nyanpasu"}, paths: []clientPath{
		{inConfig, "clash-nyanpasu/profiles.yaml", yamlFile},
		{inConfig, "Clash Nyanpasu/config/profiles.yaml", yamlFile},
		{inConfig, "Clash Nyanpasu/profiles.yaml", yamlFile},
		{inProgram, ".config/clash-nyanpasu/profiles.yaml", yamlFile},
	}},
	{client: "FlClash", programs: []string{"flclash"}, paths: []clientPath{
		{inConfig, "com.follow/clash/database.sqlite", flclashDatabase},
		{inConfig, "com.follow.clash/database.sqlite", flclashDatabase},
		{inConfig, "com.follow.clash/config.json", flclashFile},
		{inConfig, "com.follow/clash/config.json", flclashFile},
	}},
	{client: "GUI.for.Clash", programs: []string{"guiforclash"}, paths: []clientPath{
		{inLocal, "GUI.for.Clash/subscribes.yaml", guiSubscribes},
		{inProgram, "data/subscribes.yaml", guiSubscribes},
		{inProgram, "subscribes.yaml", guiSubscribes},
	}},
	{client: "GUI.for.SingBox", programs: []string{"guiforsingbox"}, paths: []clientPath{
		{inLocal, "GUI.for.SingBox/subscribes.yaml", guiSubscribes},
		{inProgram, "data/subscribes.yaml", guiSubscribes},
		{inProgram, "subscribes.yaml", guiSubscribes},
	}},
	{client: "Hiddify", programs: []string{"hiddify"}, paths: []clientPath{
		{inConfig, "Hiddify/hiddify/db.sqlite", hiddifyDatabase},
		{inProgram, "hiddify_portable_data/db.sqlite", hiddifyDatabase},
	}},
	{client: "Karing", programs: []string{"karing"},
		paths: []clientPath{{inConfig, "karing/karing/karing_subscribe.json", karingFile}}},
}

// clientJoin stands between a client's name and its profile's in what a
// subscription read from a client's file is called.
const clientJoin = " · "

// utf8BOM is the mark some editors start a file of UTF-8 with.
const utf8BOM = "\xef\xbb\xbf"

// ClientSource reports whether a subscription is called as one read from a
// client's file is (DiscoverClientSubs), rather than as a kernel's proxy
// provider or the subscription's own address.
func ClientSource(source string) bool {
	for _, f := range clientFiles {
		for _, client := range append([]string{f.client}, f.formerly...) {
			if source == client || strings.HasPrefix(source, client+clientJoin) {
				return true
			}
		}
	}
	return false
}

// clientPlaces is where the clients' files are looked for: the folders of
// the user's, and the folders the programs of the clients that run are in,
// by the index of each client in clientFiles. running is whether any client
// runs: then only those that run are read, as the plan of a client the user
// left is not the one in use.
type clientPlaces struct {
	config, local string
	programs      map[int][]string
	running       bool
}

// DiscoverClientSubs lists what the clients on this computer last heard of
// the plans of the subscriptions they use, each called by its client and
// its profile: "Sparkle · 机场". Of the clients that run, only those are;
// with none running, every client whose files are there. It reads the
// clients' files, and changes nothing.
func DiscoverClientSubs() []kernel.SubscriptionInfo {
	places := runningClients()
	places.config, _ = os.UserConfigDir()
	places.local, _ = os.UserCacheDir()
	return discoverClientSubs(places)
}

// discoverClientSubsIn is DiscoverClientSubs for the clients whose files
// are under configDir, as though none ran.
func discoverClientSubsIn(configDir string) []kernel.SubscriptionInfo {
	if configDir == "" {
		return nil
	}
	return discoverClientSubs(clientPlaces{config: configDir, local: configDir})
}

// discoverClientSubs is DiscoverClientSubs of the places given.
func discoverClientSubs(places clientPlaces) []kernel.SubscriptionInfo {
	var out []kernel.SubscriptionInfo
	listed := map[string]bool{}
	for i, f := range clientFiles {
		if _, runs := places.programs[i]; places.running && !runs {
			continue
		}
		for _, path := range places.paths(i, f) {
			for _, p := range path.read(path.path) {
				name := f.client
				if profile := profileName(p.name); profile != "" {
					name += clientJoin + profile
				}
				if listed[name] {
					continue
				}
				listed[name] = true
				out = append(out, kernel.SubscriptionInfo{Provider: name, Upload: p.upload, Download: p.download, Total: p.total, Expire: p.expire})
			}
		}
	}
	return out
}

// paths is where the files of a client are, full paths each with what reads
// it, in the order they go in.
func (places clientPlaces) paths(i int, f clientFile) []clientPath {
	var out []clientPath
	for _, p := range f.paths {
		var dirs []string
		switch p.in {
		case inConfig:
			dirs = []string{places.config}
		case inLocal:
			dirs = []string{places.local}
		case inProgram:
			dirs = places.programs[i]
		}
		for _, dir := range dirs {
			if dir != "" {
				out = append(out, clientPath{p.in, filepath.Join(dir, filepath.FromSlash(p.path)), p.read})
			}
		}
	}
	return out
}

// programKey is the name of a program as clientFile.programs are written:
// its lowercase letters and digits alone.
func programKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// clientOfProgram is the index in clientFiles of the client a program is
// one of, by its name: -1 for none.
func clientOfProgram(name string) int {
	key := programKey(name)
	for i, f := range clientFiles {
		for _, p := range f.programs {
			if strings.Contains(key, p) {
				return i
			}
		}
	}
	return -1
}

// yamlFile reads the profile.yaml or profiles.yaml of a client of mihomo.
func yamlFile(path string) []clientProfile {
	raw, ok := readClientFile(path)
	if !ok {
		return nil
	}
	return activeProfiles(yamlProfiles(raw))
}

// flclashFile reads the config.json FlClash kept its profiles in before.
func flclashFile(path string) []clientProfile {
	raw, ok := readClientFile(path)
	if !ok {
		return nil
	}
	return activeProfiles(flclashProfiles(raw))
}

// readClientFile reads a client's file, opened to be read alone. ok is
// false for what is no file, cannot be read, or is larger than
// clientFileMost: nothing of such a file is looked at.
func readClientFile(path string) (raw []byte, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() > clientFileMost {
		return nil, false
	}
	// One more than may be: a file that grew since it was measured is
	// found out.
	raw, err = io.ReadAll(io.LimitReader(f, clientFileMost+1))
	if err != nil || len(raw) > clientFileMost {
		return nil, false
	}
	return raw, true
}

// clientProfile is a profile of a client as far as it is read: what it is
// known by, its name, and what its subscription said of its plan.
type clientProfile struct {
	id, uid, name                   string
	upload, download, total, expire int64
}

// reports is whether the profile's subscription said anything of a plan: a
// quota, or traffic used.
func (p clientProfile) reports() bool { return p.total > 0 || p.upload+p.download > 0 }

// usage keeps one of the four numbers of a plan, by its name; a value that
// is no number is none.
func (p *clientProfile) usage(name, value string) {
	n, ok := userinfoNumber(value)
	if !ok {
		return
	}
	switch name {
	case "upload":
		p.upload = n
	case "download":
		p.download = n
	case "total":
		p.total = n
	case "expire":
		p.expire = n
	}
}

// activeProfiles are the profiles in use that say something of a plan:
// those current names, by what they are known by. Where the client names
// none, the one profile that says something is taken to be it; of several,
// none is.
func activeProfiles(current []string, profiles []clientProfile) []clientProfile {
	var said, active []clientProfile
	for _, p := range profiles {
		if !p.reports() {
			continue
		}
		said = append(said, p)
		for _, id := range current {
			if id != "" && (p.id == id || p.uid == id) {
				active = append(active, p)
				break
			}
		}
	}
	if len(current) == 0 && len(said) == 1 {
		return said
	}
	return active
}

// profileNameMost is how long a profile's name shows at the most, in runes.
const profileNameMost = 48

// profileName is a profile's name as it is shown: on one line, and not too
// long. A name that is an address is none: a client may call a profile by
// the address it was fetched from, which holds its token.
func profileName(name string) string {
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool { return unicode.IsControl(r) }), " ")
	name = strings.TrimSpace(name)
	if strings.Contains(name, "://") {
		return ""
	}
	if utf8.RuneCountInString(name) > profileNameMost {
		name = string([]rune(name)[:profileNameMost-1]) + "…"
	}
	return name
}

// ---- FlClash: config.json ----

// jsonScalar is a value of a JSON file that is a text or a number, as its
// text: clients write what they know a profile by as either.
type jsonScalar string

func (s *jsonScalar) UnmarshalJSON(raw []byte) error {
	*s = ""
	if len(raw) == 0 {
		return nil
	}
	switch raw[0] {
	case '"':
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		*s = jsonScalar(text)
	case '{', '[', 'n':
		// What is no single value, and null, are nothing.
	default:
		*s = jsonScalar(raw)
	}
	return nil
}

// flclashProfiles reads FlClash's config.json: the profile in use, and
// every profile with what its subscription said of its plan. A profile's
// address is of no field read here.
func flclashProfiles(raw []byte) (current []string, profiles []clientProfile) {
	type usage struct {
		Upload   jsonScalar `json:"upload"`
		Download jsonScalar `json:"download"`
		Total    jsonScalar `json:"total"`
		Expire   jsonScalar `json:"expire"`
	}
	var file struct {
		Current  jsonScalar `json:"currentProfileId"`
		Profiles []struct {
			ID    jsonScalar `json:"id"`
			Label jsonScalar `json:"label"`
			// As FlClash writes it now, and as it did before.
			Info *usage `json:"subscriptionInfo"`
			Old  *usage `json:"userInfo"`
		} `json:"profiles"`
	}
	raw = []byte(strings.TrimPrefix(string(raw), utf8BOM))
	if json.Unmarshal(raw, &file) != nil {
		return nil, nil
	}
	if file.Current != "" {
		current = []string{string(file.Current)}
	}
	for _, p := range file.Profiles {
		profile := clientProfile{id: string(p.ID), name: string(p.Label)}
		info := p.Info
		if info == nil {
			info = p.Old
		}
		if info != nil {
			profile.usage("upload", string(info.Upload))
			profile.usage("download", string(info.Download))
			profile.usage("total", string(info.Total))
			profile.usage("expire", string(info.Expire))
		}
		profiles = append(profiles, profile)
	}
	return current, profiles
}

// ---- The other clients: profile.yaml, profiles.yaml ----
//
// The files are YAML as the clients' libraries write it, and what is read
// of them is little: the key current of the document, and of each entry of
// its list items the keys id, uid, name and extra, a mapping of four
// numbers. So they are read line by line, by their indentation, without a
// YAML library: the lines of a block that is not looked for are passed
// over, whatever they hold.

// yamlLine is a line of a YAML file that says something.
type yamlLine struct {
	// indent is the column its content starts in: after the dash of an
	// entry of a list, where it starts one. dash is the column of that
	// dash, and -1 without one.
	indent, dash int
	// key and value are the two sides of "key: value", keyed; of a line
	// without a key, value is its content. A value is as it is written,
	// quotes and a comment after it included (yamlScalar).
	key, value string
	keyed      bool
}

// yamlLineOf reads a line, without its end. ok is false for a line that
// says nothing: an empty one, a comment, and the marks between documents.
func yamlLineOf(s string) (l yamlLine, ok bool) {
	i := 0
	for i < len(s) && s[i] == ' ' {
		i++
	}
	rest := strings.TrimRight(s[i:], " \t")
	if rest == "" || rest[0] == '#' || rest[0] == '\t' {
		return l, false
	}
	if i == 0 && (rest == "---" || rest == "..." || strings.HasPrefix(rest, "--- ")) {
		return l, false
	}
	l.dash = -1
	for rest == "-" || strings.HasPrefix(rest, "- ") {
		if l.dash < 0 {
			l.dash = i
		}
		after := strings.TrimLeft(rest[1:], " ")
		i += len(rest) - len(after)
		rest = after
	}
	l.indent = i
	if l.key, l.value, l.keyed = yamlKeyValue(rest); !l.keyed {
		l.value = rest
	}
	return l, true
}

// yamlKeyValue takes "key: value" apart. The key may be in quotes; one
// that is not ends at the first colon a space follows, or the line's end.
// What starts as a flow collection has no key of its own.
func yamlKeyValue(s string) (key, value string, ok bool) {
	if s == "" || s[0] == '{' || s[0] == '[' {
		return "", "", false
	}
	if s[0] == '"' || s[0] == '\'' {
		text, end, closed := yamlQuoted(s)
		rest := strings.TrimLeft(s[end:], " \t")
		if !closed || rest == "" || rest[0] != ':' {
			return "", "", false
		}
		return text, strings.TrimSpace(rest[1:]), true
	}
	for i := 0; i < len(s); i++ {
		if s[i] == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
		}
	}
	return "", "", false
}

// yamlScalar is the text of a value as it is written: what is between its
// quotes, or, written plainly, the value up to a comment. What means
// nothing (null, ~) is no text, and neither is a text that goes on over the
// lines after it, which are not read: one whose quote is not closed, or the
// mark of one in a block.
func yamlScalar(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if s[0] == '"' || s[0] == '\'' {
		text, _, closed := yamlQuoted(s)
		if !closed {
			return ""
		}
		return text
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '#' && (s[i-1] == ' ' || s[i-1] == '\t') {
			s = strings.TrimSpace(s[:i])
			break
		}
	}
	switch s {
	case "null", "Null", "NULL", "~":
		return ""
	}
	if s[0] == '|' || s[0] == '>' {
		return ""
	}
	return s
}

// yamlQuoted reads the quoted text s starts with: its text, where it ends
// in s, and whether its quote was closed. In single quotes two of them are
// one; in double quotes a backslash writes what cannot be typed.
func yamlQuoted(s string) (text string, end int, closed bool) {
	var b strings.Builder
	if s[0] == '\'' {
		for i := 1; i < len(s); i++ {
			if s[i] != '\'' {
				b.WriteByte(s[i])
				continue
			}
			if i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			return b.String(), i + 1, true
		}
		return b.String(), len(s), false
	}
	for i := 1; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			return b.String(), i + 1, true
		case '\\':
			i++
			if i == len(s) {
				return b.String(), len(s), false
			}
			digits := 0
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case 'x':
				digits = 2
			case 'u':
				digits = 4
			case 'U':
				digits = 8
			default:
				// A quote, a backslash, a slash, a space: itself.
				b.WriteByte(s[i])
			}
			if digits > 0 {
				if i+digits >= len(s) {
					return b.String(), len(s), false
				}
				if n, err := strconv.ParseUint(s[i+1:i+1+digits], 16, 32); err == nil {
					b.WriteRune(rune(n))
				}
				i += digits
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), len(s), false
}

// yamlFlow splits a flow collection, a mapping in braces or a list in
// brackets, at its commas: the members between its outer brackets, those of
// a collection inside it left whole. s starts with the collection; what
// follows its end, as a comment, is of no matter. ok is false when it does
// not end in s.
func yamlFlow(s string) (members []string, ok bool) {
	if s == "" || (s[0] != '{' && s[0] != '[') {
		return nil, false
	}
	depth, start := 0, 1
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"', '\'':
			// A quote opens a text only where a value starts: elsewhere it
			// is a letter of one written plainly.
			if before := strings.TrimRight(s[:i], " \t"); before != "" && !strings.ContainsRune("{[,:", rune(before[len(before)-1])) {
				continue
			}
			_, end, closed := yamlQuoted(s[i:])
			if !closed {
				return nil, false
			}
			i += end - 1
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				if member := strings.TrimSpace(s[start:i]); member != "" {
					members = append(members, member)
				}
				return members, true
			}
		case ',':
			if depth == 1 {
				members = append(members, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return nil, false
}

// yamlFlowMost is how many lines a flow collection is followed over.
const yamlFlowMost = 64

// yamlProfiles reads a client's profile.yaml or profiles.yaml: the
// profiles in use, as the key current names them, one or a list, and every
// entry of items with what its subscription said of its plan, under its key
// extra, or under a key subscription deeper in it, as Clash Nyanpasu writes
// it now (config: source: subscription:). A profile's address, under its
// key url, is of no key read here.
func yamlProfiles(raw []byte) (current []string, profiles []clientProfile) {
	lines := strings.Split(strings.TrimPrefix(string(raw), utf8BOM), "\n")
	const (
		elsewhere = iota
		inCurrent // the entries of the list under current
		inItems   // the entries of the list under items
	)
	at := elsewhere
	// The entries of items start with a dash in column itemsDash, and their
	// keys stand in column itemKey; those of the mapping under extra in
	// column extraKey, while inExtra. A column not yet seen is -1.
	itemsDash, itemKey, extraKey := -1, -1, -1
	inExtra := false
	// The key subscription, deeper in an entry, stands in column subAt, and
	// the keys of its mapping in column subKey; subAt is -1 outside it.
	subAt, subKey := -1, -1
	var item *clientProfile
	done := func() {
		if item != nil {
			profiles = append(profiles, *item)
		}
		item, inExtra, subAt = nil, false, -1
	}
	// flow is the members of the flow collection a value starts, followed
	// over the lines after line i where it does not end on its own; i is
	// then its last. A value that starts none has no members.
	flow := func(value string, i *int) []string {
		if value == "" || (value[0] != '{' && value[0] != '[') {
			return nil
		}
		for n := 0; ; n++ {
			if members, ok := yamlFlow(value); ok {
				return members
			}
			if n == yamlFlowMost || *i+1 >= len(lines) {
				return nil
			}
			*i++
			value += " " + strings.TrimSpace(lines[*i])
		}
	}
	// entry reads a key of an entry of items.
	entry := func(key, value string, i *int) {
		inExtra, subAt = false, -1
		switch key {
		case "id":
			item.id = yamlScalar(value)
		case "uid":
			item.uid = yamlScalar(value)
		case "name":
			item.name = yamlScalar(value)
		case "extra":
			if value == "" {
				inExtra, extraKey = true, -1
				return
			}
			for _, member := range flow(value, i) {
				if k, v, ok := yamlKeyValue(member); ok {
					item.usage(k, yamlScalar(v))
				}
			}
		}
	}

	for i := 0; i < len(lines); i++ {
		l, ok := yamlLineOf(strings.TrimRight(lines[i], "\r"))
		if !ok {
			continue
		}
		// A key of the document ends what was read before it.
		if l.dash < 0 && l.indent == 0 {
			done()
			at = elsewhere
			if !l.keyed {
				continue
			}
			switch l.key {
			case "current":
				switch {
				case l.value == "":
					at = inCurrent
				case l.value[0] == '[':
					for _, member := range flow(l.value, &i) {
						if id := yamlScalar(member); id != "" {
							current = append(current, id)
						}
					}
				default:
					if id := yamlScalar(l.value); id != "" {
						current = append(current, id)
					}
				}
			case "items":
				if l.value == "" {
					at, itemsDash, itemKey = inItems, -1, -1
					continue
				}
				// A list written on one line, each profile in braces.
				for _, member := range flow(l.value, &i) {
					fields, isMap := yamlFlow(member)
					if !isMap || member[0] != '{' {
						continue
					}
					item = &clientProfile{}
					for _, field := range fields {
						if k, v, ok := yamlKeyValue(field); ok {
							entry(k, v, &i)
						}
					}
					done()
				}
			}
			continue
		}
		switch at {
		case inCurrent:
			if l.dash >= 0 && !l.keyed {
				if id := yamlScalar(l.value); id != "" {
					current = append(current, id)
				}
			}
		case inItems:
			switch {
			case l.dash >= 0 && (itemsDash < 0 || l.dash == itemsDash):
				// Another profile.
				done()
				item, itemsDash, itemKey = &clientProfile{}, l.dash, l.indent
				switch {
				case l.keyed:
					entry(l.key, l.value, &i)
				case l.value == "":
					// Its keys follow on lines of their own, in a column
					// the first of them tells.
					itemKey = -1
				case l.value[0] == '{':
					for _, field := range flow(l.value, &i) {
						if k, v, ok := yamlKeyValue(field); ok {
							entry(k, v, &i)
						}
					}
				}
			case item == nil || l.dash >= 0:
				// A list inside a profile is of a key not looked for.
			case itemKey < 0 && l.indent > itemsDash:
				itemKey = l.indent
				fallthrough
			case l.indent == itemKey:
				if l.keyed {
					entry(l.key, l.value, &i)
				} else {
					inExtra = false
				}
			case l.indent > itemKey && inExtra:
				if extraKey < 0 {
					extraKey = l.indent
				}
				if l.indent == extraKey && l.keyed {
					item.usage(l.key, yamlScalar(l.value))
				}
			case l.indent > itemKey:
				switch {
				case subAt >= 0 && l.indent > subAt:
					if subKey < 0 {
						subKey = l.indent
					}
					if l.indent == subKey && l.keyed {
						item.usage(l.key, yamlScalar(l.value))
					}
				case l.keyed && l.key == "subscription":
					subAt, subKey = -1, -1
					if l.value == "" {
						subAt = l.indent
						break
					}
					for _, member := range flow(l.value, &i) {
						if k, v, ok := yamlKeyValue(member); ok {
							item.usage(k, yamlScalar(v))
						}
					}
				default:
					subAt = -1
				}
			}
		}
	}
	done()
	return current, profiles
}
