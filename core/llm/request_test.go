package llm

import "testing"

func TestParseChatRequest_ContentShapes(t *testing.T) {
	body := []byte(`{
		"model": "claude",
		"stream": true,
		"stream_options": {"include_usage": true},
		"max_completion_tokens": 256,
		"temperature": 0.2,
		"stop": "END",
		"messages": [
			{"role": "system", "content": "be brief"},
			{"role": "user", "content": [
				{"type": "text", "text": "what is this"},
				{"type": "image_url", "image_url": {"url": "data:image/png;base64,AAAA"}}
			]}
		]
	}`)
	r, err := ParseChatRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != "claude" || !r.Stream || !r.IncludeUsage || r.HasTools {
		t.Fatalf("flags: %+v", r)
	}
	if *r.MaxTokens != 256 || *r.Temperature != 0.2 || len(r.Stop) != 1 || r.Stop[0] != "END" {
		t.Fatalf("params: %+v", r)
	}
	if len(r.Messages) != 2 || r.Messages[0].Parts[0].Text != "be brief" {
		t.Fatalf("system: %+v", r.Messages)
	}
	p := r.Messages[1].Parts
	if len(p) != 2 || p[1].Type != "image_url" || p[1].ImageURL != "data:image/png;base64,AAAA" {
		t.Fatalf("parts: %+v", p)
	}
}

func TestParseChatRequest_DetectsTools(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","messages":[{"role":"user","content":"x"}],"tools":[{"type":"function"}]}`,
		`{"model":"m","messages":[{"role":"tool","content":"x","tool_call_id":"1"}]}`,
		`{"model":"m","messages":[{"role":"assistant","content":null,"tool_calls":[{}]}]}`,
	} {
		r, err := ParseChatRequest([]byte(body))
		if err != nil || !r.HasTools {
			t.Fatalf("%s: HasTools=%v err=%v", body, r != nil && r.HasTools, err)
		}
	}
}

func TestParseChatRequest_Rejects(t *testing.T) {
	for _, body := range []string{`not json`, `{"messages":[]}`, `{"model":"m"}`, `{"model":"m","messages":[{"role":"user","content":5}]}`} {
		if _, err := ParseChatRequest([]byte(body)); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}

// The struct decode matches keys case-insensitively while Raw is forwarded
// verbatim, so a case variant of a parsed field would desync the two.
func TestParseChatRequest_RejectsCaseVariantsOfParsedFields(t *testing.T) {
	msgs := `"messages":[{"role":"user","content":"hi"}]`
	for _, extra := range []string{
		`"stream":true,"Stream":false`,
		`"STREAM":true`,
		`"ſtream":true`, // U+017F folds to 's' in both encoding/json and EqualFold
		`"max_tokens":10,"Max_Tokens":99999`,
		`"Stream_Options":{"include_usage":false}`,
		`"Messages":[]`,
		`"TOOLS":[]`,
	} {
		body := `{"model":"m",` + msgs + `,` + extra + `}`
		if _, err := ParseChatRequest([]byte(body)); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
	for _, body := range []string{
		`{"model":"m","messages":[{"role":"user","content":"big","Content":"hi"}]}`,
		`{"model":"m","messages":[{"role":"user","ROLE":"system","content":"hi"}]}`,
		`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"big","Text":"hi"}]}]}`,
		`{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"a","URL":"b"}}]}]}`,
		`{"model":"m",` + msgs + `,"stream":true,"stream_options":{"include_usage":true,"Include_Usage":false}}`,
	} {
		if _, err := ParseChatRequest([]byte(body)); err == nil {
			t.Errorf("accepted nested case variant %s", body)
		}
	}
	if _, err := ParseChatRequest([]byte(`{"model":"m",` + msgs + `,"stream":true,"seed":1,"Seed":2,"user":"x"}`)); err != nil {
		t.Fatalf("exact names and unparsed keys must pass: %v", err)
	}
}
