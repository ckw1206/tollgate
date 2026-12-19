package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

type Part struct {
	Type     string // "text" | "image_url"
	Text     string
	ImageURL string
}

type Message struct {
	Role  string
	Parts []Part
}

type ChatRequest struct {
	Raw          map[string]json.RawMessage // original body, forwarded as-is to OpenAI-compatible upstreams
	Model        string
	Stream       bool
	IncludeUsage bool // client asked for stream_options.include_usage
	HasTools     bool
	Messages     []Message
	Temperature  *float64
	TopP         *float64
	MaxTokens    *int
	Stop         []string
}

type wireMessage struct {
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	ToolCalls json.RawMessage `json:"tool_calls"`
}

type wirePart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

// MaxOutputTokens bounds a client's max_tokens / max_completion_tokens. It is
// far above any real model's output limit, and low enough that the
// reservation estimate (tokens × price) stays well inside int64.
const MaxOutputTokens = 1 << 24

func ParseChatRequest(body []byte) (*ChatRequest, error) {
	r := &ChatRequest{}
	if err := json.Unmarshal(body, &r.Raw); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := rejectCaseVariantKeys(r.Raw); err != nil {
		return nil, err
	}
	var w struct {
		Model         string `json:"model"`
		Stream        bool   `json:"stream"`
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
		Messages            []wireMessage   `json:"messages"`
		Temperature         *float64        `json:"temperature"`
		TopP                *float64        `json:"top_p"`
		MaxTokens           *int            `json:"max_tokens"`
		MaxCompletionTokens *int            `json:"max_completion_tokens"`
		Stop                json.RawMessage `json:"stop"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("invalid request: %w", err)
	}
	if w.Model == "" {
		return nil, fmt.Errorf("model is required")
	}
	if len(w.Messages) == 0 {
		return nil, fmt.Errorf("messages is required")
	}
	r.Model, r.Stream, r.Temperature, r.TopP = w.Model, w.Stream, w.Temperature, w.TopP
	r.IncludeUsage = w.StreamOptions != nil && w.StreamOptions.IncludeUsage
	for _, f := range []struct {
		name string
		v    *int
	}{{"max_tokens", w.MaxTokens}, {"max_completion_tokens", w.MaxCompletionTokens}} {
		if f.v != nil && (*f.v < 0 || *f.v > MaxOutputTokens) {
			return nil, fmt.Errorf("%s must be between 0 and %d", f.name, MaxOutputTokens)
		}
	}
	r.MaxTokens = w.MaxCompletionTokens
	if r.MaxTokens == nil {
		r.MaxTokens = w.MaxTokens
	}
	_, hasTools := r.Raw["tools"]
	_, hasFuncs := r.Raw["functions"]
	r.HasTools = hasTools || hasFuncs

	if len(w.Stop) > 0 && string(w.Stop) != "null" {
		var one string
		if json.Unmarshal(w.Stop, &one) == nil {
			r.Stop = []string{one}
		} else if err := json.Unmarshal(w.Stop, &r.Stop); err != nil {
			return nil, fmt.Errorf("stop must be a string or array of strings")
		}
	}

	for i, m := range w.Messages {
		if m.Role == "tool" || m.Role == "function" || (len(m.ToolCalls) > 0 && string(m.ToolCalls) != "null") {
			r.HasTools = true
		}
		msg := Message{Role: m.Role}
		switch {
		case len(m.Content) == 0 || string(m.Content) == "null":
		case m.Content[0] == '"':
			var s string
			json.Unmarshal(m.Content, &s)
			msg.Parts = []Part{{Type: "text", Text: s}}
		case m.Content[0] == '[':
			var parts []wirePart
			if err := json.Unmarshal(m.Content, &parts); err != nil {
				return nil, fmt.Errorf("messages[%d].content: %w", i, err)
			}
			for _, p := range parts {
				switch p.Type {
				case "text":
					msg.Parts = append(msg.Parts, Part{Type: "text", Text: p.Text})
				case "image_url":
					msg.Parts = append(msg.Parts, Part{Type: "image_url", ImageURL: p.ImageURL.URL})
				}
			}
		default:
			return nil, fmt.Errorf("messages[%d].content must be a string or array", i)
		}
		r.Messages = append(r.Messages, msg)
	}
	return r, nil
}

// The struct decode below matches keys case-insensitively (last key wins),
// while Raw is forwarded verbatim, so a case variant of a field the gateway
// reads (say "Stream" next to "stream", or "Content" inside a message) would
// make the gateway and the upstream disagree about what was asked. These are
// the fields the gateway reads, per object.
var (
	parsedFields = []string{"model", "stream", "stream_options", "messages", "max_tokens",
		"max_completion_tokens", "temperature", "top_p", "stop", "tools", "functions"}
	streamOptionFields = []string{"include_usage"}
	messageFields      = []string{"role", "content", "tool_calls"}
	partFields         = []string{"type", "text", "image_url"}
	imageURLFields     = []string{"url"}
)

// rejectCaseVariantKeys refuses any key that case-folds onto a parsed field
// without being its exact name, at the top level and in every nested object
// the gateway reads. Shapes it doesn't recognize are left to the decode.
func rejectCaseVariantKeys(raw map[string]json.RawMessage) error {
	if err := caseVariant("", raw, parsedFields); err != nil {
		return err
	}
	if err := caseVariantIn("stream_options", raw["stream_options"], streamOptionFields); err != nil {
		return err
	}
	var msgs []json.RawMessage
	if json.Unmarshal(raw["messages"], &msgs) != nil {
		return nil
	}
	for i, mb := range msgs {
		var m map[string]json.RawMessage
		if json.Unmarshal(mb, &m) != nil {
			continue
		}
		at := fmt.Sprintf("messages[%d]", i)
		if err := caseVariant(at, m, messageFields); err != nil {
			return err
		}
		var parts []json.RawMessage
		if json.Unmarshal(m["content"], &parts) != nil {
			continue
		}
		for j, pb := range parts {
			var p map[string]json.RawMessage
			if json.Unmarshal(pb, &p) != nil {
				continue
			}
			pat := fmt.Sprintf("%s.content[%d]", at, j)
			if err := caseVariant(pat, p, partFields); err != nil {
				return err
			}
			if err := caseVariantIn(pat+".image_url", p["image_url"], imageURLFields); err != nil {
				return err
			}
		}
	}
	return nil
}

// caseVariantIn is caseVariant for a nested object given as raw JSON; anything
// that isn't an object is skipped.
func caseVariantIn(at string, b json.RawMessage, fields []string) error {
	var obj map[string]json.RawMessage
	if len(b) == 0 || json.Unmarshal(b, &obj) != nil {
		return nil
	}
	return caseVariant(at, obj, fields)
}

func caseVariant(at string, obj map[string]json.RawMessage, fields []string) error {
	for k := range obj {
		for _, f := range fields {
			if k != f && strings.EqualFold(k, f) {
				if at != "" {
					return fmt.Errorf("unknown field %q in %s (did you mean %q?)", k, at, f)
				}
				return fmt.Errorf("unknown field %q (did you mean %q?)", k, f)
			}
		}
	}
	return nil
}

// SystemText joins all system/developer message text, for providers with a separate system field.
func (r *ChatRequest) SystemText() string {
	var out string
	for _, m := range r.Messages {
		if m.Role != "system" && m.Role != "developer" {
			continue
		}
		for _, p := range m.Parts {
			if p.Type == "text" {
				if out != "" {
					out += "\n\n"
				}
				out += p.Text
			}
		}
	}
	return out
}
