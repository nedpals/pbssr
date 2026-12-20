package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nedpals/playground/pbssr/examples/ssr-fixtures/internal/matched"
)

type templateVerify struct {
	Check          matched.Check `json:"check"`
	BytesEqual     bool          `json:"bytes_equal"`
	DOMEqual       bool          `json:"dom_equal"`
	BootstrapEqual bool          `json:"bootstrap_equal"`
}

type verifyRecord struct {
	Variant        string           `json:"variant"`
	Case           string           `json:"case"`
	Charset        string           `json:"charset"`
	Items          int              `json:"items"`
	RenderedItems  int              `json:"rendered_items"`
	Total          int              `json:"total"`
	PBSSR          matched.Check    `json:"pbssr"`
	Node           matched.Check    `json:"node"`
	BytesEqual     bool             `json:"bytes_equal"`
	DOMEqual       bool             `json:"dom_equal"`
	BootstrapEqual bool             `json:"bootstrap_equal"`
	GoTemplate     *templateVerify  `json:"go_template,omitempty"`
	PBSSRStream    *streamSemantics `json:"pbssr_stream,omitempty"`
	NodeStream     *streamSemantics `json:"node_stream,omitempty"`
}

type verifyReport struct {
	GeneratedAt   string         `json:"generated_at"`
	Config        map[string]any `json:"config"`
	Records       []verifyRecord `json:"records"`
	AllEquivalent bool           `json:"all_equivalent"`
	ElapsedMS     float64        `json:"elapsed_ms"`
}

func fetchCheckedBody(client *http.Client, target string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, readErr := io.ReadAll(res.Body)
	if readErr != nil {
		return nil, fmt.Errorf("read body: %w", readErr)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d: %s", res.StatusCode, truncate(string(body), 200))
	}
	return body, nil
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "..."
}

func validateStreamSemantics(label string, semantics streamSemantics) error {
	if !semantics.Chunked {
		return fmt.Errorf("%s stream response is not chunked", label)
	}
	if semantics.Chunks < 2 {
		return fmt.Errorf("%s stream chunks = %d, want at least 2", label, semantics.Chunks)
	}
	if !semantics.FirstChunkHasFallback {
		return fmt.Errorf("%s first stream chunk missing Suspense fallback", label)
	}
	if semantics.FirstChunkBytes >= semantics.BodyBytes {
		return fmt.Errorf("%s first stream chunk bytes = %d, body = %d", label, semantics.FirstChunkBytes, semantics.BodyBytes)
	}
	return nil
}

func runVerify(opts options) error {
	started := time.Now()
	variants, err := matched.ParseVariantList(opts.variants, true)
	if err != nil {
		return err
	}
	pages := matched.PageCases
	if opts.cases != "" {
		pages, err = matched.ParseCaseList(opts.cases)
		if err != nil {
			return err
		}
	}
	charsets, err := parseCharsets(opts.charsets, []string{"ascii", "escape"})
	if err != nil {
		return err
	}

	pbStack, err := startPBSSRStack(opts, variants, "pooled")
	if err != nil {
		return err
	}
	defer pbStack.stop()
	nodeStack, err := startNodeStack(opts, variants, false, false)
	if err != nil {
		return err
	}
	defer nodeStack.stop()
	var templateStack *processStack
	if opts.goTemplateBin != "" {
		templateStack, err = startGoTemplateStack(opts)
		if err != nil {
			return err
		}
		defer templateStack.stop()
	}

	client := newHTTPClient(60 * time.Second)
	defer client.CloseIdleConnections()

	records := make([]verifyRecord, 0, len(variants)*len(pages)*len(charsets))
	allEquivalent := true
	templateChecks := 0
	streamChecks := 0
	for _, charset := range charsets {
		for _, page := range pages {
			var templateCheck matched.Check
			if templateStack != nil {
				target := strings.TrimRight(templateStack.baseURL, "/") + "/render?" + matched.Query("go-template", page, charset)
				body, err := fetchCheckedBody(client, target)
				if err != nil {
					return fmt.Errorf("go-template %s/%s: %w", page.Name, charset, err)
				}
				templateCheck, err = matched.Verify(string(body), "go-template", page, charset)
				if err != nil {
					return fmt.Errorf("go-template %s/%s verify: %w", page.Name, charset, err)
				}
				templateChecks++
			}
			for _, variant := range variants {
				query := matched.Query(variant.Name, page, charset)
				pbTarget := strings.TrimRight(pbStack.baseURL, "/") + "/render?" + query
				nodeTarget := strings.TrimRight(nodeStack.baseURL, "/") + "/render?" + query
				var (
					pbBody     []byte
					nodeBody   []byte
					pbStream   *streamSemantics
					nodeStream *streamSemantics
				)
				if variant.Name == matched.StreamVariant.Name {
					var pbSem, nodeSem streamSemantics
					pbBody, pbSem, err = fetchChunkedBody(pbTarget)
					if err != nil {
						return fmt.Errorf("pbssr stream %s/%s/%s: %w", variant.Name, page.Name, charset, err)
					}
					nodeBody, nodeSem, err = fetchChunkedBody(nodeTarget)
					if err != nil {
						return fmt.Errorf("node stream %s/%s/%s: %w", variant.Name, page.Name, charset, err)
					}
					if err := validateStreamSemantics("pbssr", pbSem); err != nil {
						return fmt.Errorf("%s/%s/%s: %w", variant.Name, page.Name, charset, err)
					}
					if err := validateStreamSemantics("node", nodeSem); err != nil {
						return fmt.Errorf("%s/%s/%s: %w", variant.Name, page.Name, charset, err)
					}
					pbStream = &pbSem
					nodeStream = &nodeSem
					streamChecks++
				} else {
					pbBody, err = fetchCheckedBody(client, pbTarget)
					if err != nil {
						return fmt.Errorf("pbssr %s/%s/%s: %w", variant.Name, page.Name, charset, err)
					}
					nodeBody, err = fetchCheckedBody(client, nodeTarget)
					if err != nil {
						return fmt.Errorf("node %s/%s/%s: %w", variant.Name, page.Name, charset, err)
					}
				}
				pbCheck, err := matched.Verify(string(pbBody), variant.Name, page, charset)
				if err != nil {
					return fmt.Errorf("pbssr %s/%s/%s verify: %w", variant.Name, page.Name, charset, err)
				}
				nodeCheck, err := matched.Verify(string(nodeBody), variant.Name, page, charset)
				if err != nil {
					return fmt.Errorf("node %s/%s/%s verify: %w", variant.Name, page.Name, charset, err)
				}
				record := verifyRecord{
					Variant:       variant.Name,
					Case:          page.Name,
					Charset:       charset,
					Items:         page.Items,
					RenderedItems: page.RenderedItems,
					Total:         page.Total,
					PBSSR:         pbCheck,
					Node:          nodeCheck,
					BytesEqual:    pbCheck.SHA256 == nodeCheck.SHA256 && pbCheck.BodyBytes == nodeCheck.BodyBytes,
					DOMEqual:      pbCheck.DOMSHA256 == nodeCheck.DOMSHA256,
					BootstrapEqual: pbCheck.BootstrapSHA256 == nodeCheck.BootstrapSHA256 &&
						pbCheck.BootstrapBytes == nodeCheck.BootstrapBytes,
					PBSSRStream: pbStream,
					NodeStream:  nodeStream,
				}
				if templateStack != nil {
					record.GoTemplate = &templateVerify{
						Check:      templateCheck,
						BytesEqual: templateCheck.SHA256 == pbCheck.SHA256 && templateCheck.BodyBytes == pbCheck.BodyBytes,
						DOMEqual:   templateCheck.DOMSHA256 == pbCheck.DOMSHA256,
						BootstrapEqual: templateCheck.BootstrapSHA256 == pbCheck.BootstrapSHA256 &&
							templateCheck.BootstrapBytes == pbCheck.BootstrapBytes,
					}
					if !record.GoTemplate.DOMEqual || !record.GoTemplate.BootstrapEqual {
						allEquivalent = false
					}
				}
				if !record.BytesEqual || !record.DOMEqual || !record.BootstrapEqual {
					allEquivalent = false
				}
				records = append(records, record)
			}
		}
	}

	report := verifyReport{
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Config:        opts.config(),
		Records:       records,
		AllEquivalent: allEquivalent,
		ElapsedMS:     round3(float64(time.Since(started).Nanoseconds()) / 1e6),
	}
	if err := writeJSON(opts.outPath, report); err != nil {
		return err
	}
	summary := fmt.Sprintf("verify: variants=%d cases=%d charsets=%d records=%d all_equivalent=%t elapsed_ms=%.1f\n",
		len(variants), len(pages), len(charsets), len(records), allEquivalent, report.ElapsedMS)
	if templateStack != nil {
		summary += fmt.Sprintf("go_template: cases=%d checks=%d all_present=true\n", len(pages)*len(charsets), templateChecks)
	}
	if streamChecks > 0 {
		summary += fmt.Sprintf("stream_semantics: checked=%d chunked=true first_chunk_fallback=true\n", streamChecks)
	}
	if opts.summaryPath != "" {
		if err := writeText(opts.summaryPath, summary); err != nil {
			return err
		}
	}
	fmt.Print(summary)
	if !allEquivalent {
		for _, record := range records {
			if !record.BytesEqual || !record.DOMEqual || !record.BootstrapEqual {
				return fmt.Errorf("equivalence mismatch for %s/%s/%s: bytes=%t dom=%t bootstrap=%t",
					record.Variant, record.Case, record.Charset,
					record.BytesEqual, record.DOMEqual, record.BootstrapEqual)
			}
			if record.GoTemplate != nil && (!record.GoTemplate.DOMEqual || !record.GoTemplate.BootstrapEqual) {
				return fmt.Errorf("go-template mismatch for %s/%s: dom=%t bootstrap=%t",
					record.Case, record.Charset, record.GoTemplate.DOMEqual, record.GoTemplate.BootstrapEqual)
			}
		}
		return fmt.Errorf("verification mismatch")
	}
	return nil
}
