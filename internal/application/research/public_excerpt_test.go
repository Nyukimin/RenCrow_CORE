package research

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

func TestPublicEvidenceExcerptSelectsValuesAcrossLanguages(t *testing.T) {
	for _, tc := range []struct{ question, distracting, relevant, want string }{
		{"Voyagerのバージョンは何ですか？", "Voyager is a convenient product. ", "We tested Voyager 2.4.8-12 on this machine. ", "2.4.8-12"},
		{"10分後は何°Fに下げて、そこから何分？", "The scent of baked cake fills the room. ", "Bake for 10 minutes then lower temperature to 310°F and bake another 18 minutes. ", "310°F"},
	} {
		body := strings.Repeat(tc.distracting, 75) + tc.relevant + strings.Repeat(" Unrelated background.", 70)
		excerpt, start, end := PublicEvidenceExcerpt(body, tc.question)
		if !strings.Contains(excerpt, tc.want) || string([]rune(body)[start:end]) != excerpt {
			t.Fatalf("excerpt [%d,%d] did not preserve the relevant body span", start, end)
		}
	}
}

func TestLocalPublicEvidenceSelectorRetainsExactBodyOnly(t *testing.T) {
	const answer = "The structure ended under the reign of King Caspar."
	body := strings.Repeat("A background sentence. ", 200) + answer + strings.Repeat(" Later events.", 150)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Operation string
			Input     documentUnderstandingInput
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Errorf("analysis input: %v", err)
		}
		for _, passage := range input.Input.Paragraphs {
			if strings.Contains(passage.Text, answer) {
				writeAnalysisChatResponse(t, w, fmt.Sprintf(`{"claims":[{"id":"claim-1","text":"架空のモデル生成文","paragraph_ids":[%q]}],"unresolved":[]}`, passage.ID))
				return
			}
		}
		t.Errorf("supporting source passage was omitted")
		writeAnalysisChatResponse(t, w, `{"claims":[],"unresolved":[]}`)
	}))
	defer server.Close()
	port := newTestAnalysisPort(t, server.URL, &http.Client{Timeout: time.Second})
	charged := 0
	request := engine.AcquisitionRequest{
		Request:             c.Request{Objective: "工事が終わったのは誰の治世？ 出典も教えて。"},
		ReserveAnalysisCall: func() (bool, error) { charged++; return true, nil },
	}
	got, start, end, err := port.SelectPublicEvidence(context.Background(), request, "https://publisher.example/architecture", body, 0)
	if err != nil || charged != 1 || !strings.Contains(got, answer) || string([]rune(body)[start:end]) != got || strings.Contains(got, "架空") {
		t.Fatalf("selector did not preserve original evidence, charge %d, offsets [%d,%d], error %v", charged, start, end, err)
	}
}
