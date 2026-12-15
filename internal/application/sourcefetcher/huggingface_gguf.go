package sourcefetcher

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	infra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

// ModelEvidence describes one publisher-labelled standalone GGUF artifact.
// File bytes and filename labels are not measured VRAM/KV or runtime claims.
type ModelEvidence struct {
	Repo               string    `json:"repo"`
	Revision           string    `json:"revision"`
	LicenseLabel       string    `json:"license_label"`
	Filename           string    `json:"filename"`
	FileBytes          int64     `json:"file_bytes"`
	QuantizationLabel  string    `json:"quantization_label"`
	PublishedSHA256    string    `json:"published_lfs_sha256"`
	FileURL            string    `json:"file_url"`
	APIURL             string    `json:"api_url"`
	BodySHA256         string    `json:"api_body_sha256"`
	FetchedAt          time.Time `json:"fetched_at"`
	FileField          string    `json:"file_field"`
	QuantizationSource string    `json:"quantization_source"`
	LicenseSource      string    `json:"license_source"`
}

var (
	publicRepo      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,95}/[A-Za-z0-9_][A-Za-z0-9_.-]{0,95}$`)
	standaloneGGUF  = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9_.-]{0,200}[-.](Q[45]_[01]|Q8_0|Q[2-6]_K(?:_[SML])?)\.gguf$`)
	revisionSHA     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	lfsSHA          = regexp.MustCompile(`^[0-9a-f]{64}$`)
	licenseLabel    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9+_.-]{0,80}$`)
	errInvalidModel = errors.New("missing or inconsistent public GGUF metadata")
)

// LookupPublicGGUF uses the same Hub planner as the registry, without registry
// overrides, stored credentials, or any call to /resolve/ or a weight URL.
func LookupPublicGGUF(ctx context.Context, repo, filename string) (ModelEvidence, error) {
	return fetchPublicGGUF(ctx, infra.NewHTTPFetcher(), repo, filename)
}

func fetchPublicGGUF(ctx context.Context, client wg.FetchProvider, repo, filename string) (ModelEvidence, error) {
	match := standaloneGGUF.FindStringSubmatch(filename)
	if !publicRepo.MatchString(repo) || match == nil || strings.Contains(repo, "..") || strings.Contains(repo, "--") || strings.Contains(filename, "..") {
		return ModelEvidence{}, wg.NewError(wg.ErrInvalidURL, "expected owner/repo and an exact standalone quantized GGUF filename")
	}
	page := "https://huggingface.co/" + repo
	plan := planSourceAPI(l1sqlite.L1SourceRegistryEntry{Kind: l1sqlite.L1SourceKindHuggingFace, URL: page})
	if plan.FetchURL != "https://huggingface.co/api/models/"+repo {
		return ModelEvidence{}, errInvalidModel
	}
	endpoint := plan.FetchURL + "?blobs=true"
	const capBytes = 1 << 20
	a, err := client.Fetch(ctx, endpoint, wg.FetchPolicy{MaxRedirects: 0, RequestTimeout: 8 * time.Second, MaxBodyBytes: capBytes})
	if err != nil {
		return ModelEvidence{}, err
	}
	if a.StatusCode != 200 || a.FinalURL != endpoint || len(a.Redirects) != 0 || !strings.EqualFold(a.ContentType, "application/json") || a.FetchedAt.IsZero() || len(a.Body) > capBytes || !utf8.Valid(a.Body) {
		return ModelEvidence{}, errInvalidModel
	}

	var model struct {
		ID, SHA                  string
		Private, Gated, Disabled json.RawMessage
		CardData                 struct{ License string }
		Siblings                 []struct {
			RFilename string
			Size      int64
			LFS       struct {
				Size   int64
				SHA256 string
			}
		}
	}
	if json.Unmarshal(a.Body, &model) != nil || model.ID != repo || !revisionSHA.MatchString(model.SHA) || !licenseLabel.MatchString(model.CardData.License) {
		return ModelEvidence{}, errInvalidModel
	}
	if string(model.Private) != "false" || string(model.Gated) != "false" || (model.Disabled != nil && string(model.Disabled) != "false") {
		return ModelEvidence{}, wg.NewError(wg.ErrBlockedByPolicy, "not confirmed public and ungated")
	}
	index := -1
	for i, f := range model.Siblings {
		if f.RFilename != filename {
			continue
		}
		if index != -1 || f.Size <= 0 || f.LFS.Size != f.Size || !lfsSHA.MatchString(f.LFS.SHA256) {
			return ModelEvidence{}, errInvalidModel
		}
		index = i
	}
	if index < 0 {
		return ModelEvidence{}, wg.NewError(wg.ErrEmptyContent, "exact file absent")
	}
	f := model.Siblings[index]
	field := fmt.Sprintf("siblings[%d]", index)
	return ModelEvidence{
		Repo: repo, Revision: model.SHA, LicenseLabel: model.CardData.License, Filename: filename,
		FileBytes: f.Size, QuantizationLabel: strings.ToUpper(match[1]), PublishedSHA256: f.LFS.SHA256,
		FileURL: page + "/blob/" + model.SHA + "/" + filename, APIURL: endpoint,
		BodySHA256: fmt.Sprintf("%x", sha256.Sum256(a.Body)), FetchedAt: a.FetchedAt.UTC(),
		FileField: field, QuantizationSource: field + ".rfilename", LicenseSource: "cardData.license",
	}, nil
}
