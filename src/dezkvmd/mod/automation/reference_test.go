package automation

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"imuslab.com/dezkvm/dezkvmd/mod/operate"
)

// TestReference compares what is written about the API with what it does.
func TestReference(t *testing.T) {
	raw, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths      map[string]map[string]json.RawMessage
		Components map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile("API.md")
	reference := string(text)

	var real, inFile, inText []string
	for _, r := range routes {
		real = append(real, strings.Replace(r.pattern, "/ports/{name}", "/ports/{port}", 1))
	}
	for path, methods := range spec.Paths {
		for method := range methods {
			if method != "parameters" {
				inFile = append(inFile, strings.ToUpper(method)+" "+path)
			}
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^### ((?:GET|PUT|POST|DELETE) /\S*)$`).FindAllStringSubmatch(reference, -1) {
		inText = append(inText, m[1])
	}
	for _, list := range []*[]string{&real, &inFile, &inText} {
		slices.Sort(*list)
	}
	if !slices.Equal(real, inFile) {
		t.Errorf("openapi.json has\n%s\ninstead of\n%s", strings.Join(inFile, "\n"), strings.Join(real, "\n"))
	}
	if !slices.Equal(real, inText) {
		t.Errorf("API.md has\n%s\ninstead of\n%s", strings.Join(inText, "\n"), strings.Join(real, "\n"))
	}

	for _, m := range regexp.MustCompile(`"#/components/(\w+)/(\w+)"`).FindAllStringSubmatch(string(raw), -1) {
		if spec.Components[m[1]][m[2]] == nil {
			t.Errorf("openapi.json: there is no %s", m[0])
		}
	}
	names := map[string]bool{}
	for _, m := range regexp.MustCompile(`"operationId": "(\w+)"`).FindAllStringSubmatch(string(raw), -1) {
		if names[m[1]] {
			t.Errorf("openapi.json: %s is there twice", m[1])
		}
		names[m[1]] = true
	}

	// All values that programs may compare
	words := slices.Concat(EventTypes, operate.MouseActions, operate.MouseButtons, operate.ScrollWays, operate.PowerActions, operate.DriveSides, operate.ExistingFiles)
	for code := range statusOf {
		words = append(words, string(code))
	}
	for _, word := range words {
		if !strings.Contains(string(raw), `"`+word+`"`) {
			t.Errorf("%s is missing in openapi.json", word)
		}
		if !strings.Contains(reference, "`"+word+"`") && !strings.Contains(reference, `"`+word+`"`) {
			t.Errorf("%s is missing in API.md", word)
		}
	}
	for code, status := range statusOf {
		if !regexp.MustCompile("\\| `" + string(code) + "` \\| " + strconv.Itoa(status) + " \\|").MatchString(reference) {
			t.Errorf("API.md has another status for %s", code)
		}
	}
}
