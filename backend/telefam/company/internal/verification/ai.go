package verification

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// EnvAIReviewer calls an OpenAI-compatible vision endpoint when configured
// via TELEFAM_VERIFICATION_AI_URL (and OPENAI_API_KEY / TELEFAM_VERIFICATION_AI_KEY).
// When unconfigured it returns an error, which routes the application to
// manual review instead of auto-approving — the safe default.
type EnvAIReviewer struct {
	URL        string
	APIKey     string
	Model      string
	HTTPClient *http.Client
}

func NewEnvAIReviewer() *EnvAIReviewer {
	url := strings.TrimSpace(os.Getenv("TELEFAM_VERIFICATION_AI_URL"))
	key := strings.TrimSpace(os.Getenv("TELEFAM_VERIFICATION_AI_KEY"))
	if key == "" {
		key = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
	}
	model := strings.TrimSpace(os.Getenv("TELEFAM_VERIFICATION_AI_MODEL"))
	if model == "" {
		model = "gpt-4o-mini"
	}
	return &EnvAIReviewer{URL: url, APIKey: key, Model: model, HTTPClient: &http.Client{Timeout: 30 * time.Second}}
}

func (r *EnvAIReviewer) Review(input AIReviewInput) (AIReviewResult, error) {
	if r == nil || strings.TrimSpace(r.URL) == "" {
		return AIReviewResult{}, fmt.Errorf("verification AI reviewer not configured")
	}
	prompt := fmt.Sprintf(
		"Review identity documents for Telefam tier=%s doc_type=%s applicant=%q (%s, %s). "+
			"Compare the selfie against the ID document photo, check liveness, document readability, name match and tampering. "+
			"Reply with ONLY JSON: {\"decision\":\"approve|reject|unsure\",\"confidence\":0..1,\"face_match_score\":0..1,\"liveness_ok\":bool,\"doc_readable\":bool,\"name_match\":bool,\"tamper_flag\":bool,\"summary\":\"short reason\"}",
		input.TierCode, input.DocType, input.FullName, input.Username, input.Email)

	content := []map[string]any{{"type": "text", "text": prompt}}
	addImage := func(label string, b []byte) {
		if len(b) == 0 {
			return
		}
		mime := http.DetectContentType(b)
		content = append(content, map[string]any{
			"type": "text", "text": label,
		})
		content = append(content, map[string]any{
			"type": "image_url",
			"image_url": map[string]any{
				"url": "data:" + mime + ";base64," + b64(b),
			},
		})
	}
	addImage("Selfie:", input.SelfieBytes)
	addImage("ID front:", input.IDFrontBytes)
	addImage("ID back:", input.IDBackBytes)

	body, _ := json.Marshal(map[string]any{
		"model": r.Model,
		"messages": []map[string]any{
			{"role": "user", "content": content},
		},
		"temperature": 0,
	})
	req, err := http.NewRequest(http.MethodPost, r.URL, bytes.NewReader(body))
	if err != nil {
		return AIReviewResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.APIKey)
	}
	client := r.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return AIReviewResult{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AIReviewResult{}, fmt.Errorf("verification AI endpoint status %d", resp.StatusCode)
	}
	var envelope struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || len(envelope.Choices) == 0 {
		return AIReviewResult{}, fmt.Errorf("verification AI endpoint returned no choices")
	}
	text := strings.TrimSpace(envelope.Choices[0].Message.Content)
	// Tolerate code fences.
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(strings.TrimSpace(text), "```")
	var out AIReviewResult
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return AIReviewResult{}, fmt.Errorf("verification AI response not JSON: %w", err)
	}
	if out.ReviewerTag == "" {
		out.ReviewerTag = "ai:" + r.Model
	}
	return out, nil
}

func b64(b []byte) string {
	const enc = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var sb strings.Builder
	for i := 0; i < len(b); i += 3 {
		var v uint32
		n := 0
		for j := 0; j < 3 && i+j < len(b); j++ {
			v = v<<8 | uint32(b[i+j])
			n++
		}
		v <<= uint(8 * (3 - n))
		for j := 0; j < n+1; j++ {
			sb.WriteByte(enc[(v>>uint(18-6*j))&0x3F])
		}
		for j := 0; j < 3-n; j++ {
			sb.WriteByte('=')
		}
	}
	return sb.String()
}
