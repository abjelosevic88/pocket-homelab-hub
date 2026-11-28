package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
)

// Passes: the tickets and boarding passes coming up, with their barcodes, so
// a phone can show them at the gate without a connection (the browser keeps
// them encrypted). An app that keeps passes (passApps: Pocket Wallet) offers
// "<slug>:passes" and answers PassesPath; Hub declares a link to it
// (registerWithCore), which the admin switches on in Core → Links.
// The widget link never carries a barcode.
const PassesPath = "/api/v1/passes/offline"

// passesScope is the link Hub asks an app for its passes with.
func passesScope(slug string) string { return slug + ":passes" }

// passApps are the apps whose "<slug>:passes" means this answer. The name
// alone is not enough: Pocket Email's mail:passes is its .pkpass files, for Wallet.
var passApps = map[string]bool{"wallet": true}

const (
	maxPasses   = 12
	maxCodeSVG  = 256 << 10
	passesLimit = 4 << 20
)

// pass is one ticket or boarding pass as the phone shows it. Code is the
// barcode as a data: URL of an SVG picture (shown with <img>, never inline).
type pass struct {
	App         string `json:"app"`      // the app's slug in Core
	AppName     string `json:"app_name"` // what people call it
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	KindLabel   string `json:"kind_label,omitempty"`
	Name        string `json:"name"`
	Issuer      string `json:"issuer,omitempty"`
	StartsAt    string `json:"starts_at,omitempty"`
	EndsAt      string `json:"ends_at,omitempty"`
	Venue       string `json:"venue,omitempty"`
	Destination string `json:"destination,omitempty"`
	Seat        string `json:"seat,omitempty"`
	Gate        string `json:"gate,omitempty"`
	Ref         string `json:"ref,omitempty"`
	Holder      string `json:"holder,omitempty"`
	Color       string `json:"color,omitempty"`
	CodeFormat  string `json:"code_format,omitempty"`
	Code        string `json:"code,omitempty"`
	URL         string `json:"url,omitempty"`
}

var (
	passColor = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)
	passTime  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2}(:\d{2})?)?$`)
)

// handlePasses answers the passes coming up in every app that offers them
// and whose link is on for the person. An app that cannot be reached is
// left out ("failed"); "off" says why an app's passes are not here when a
// switch in Core is the reason.
func (s *Server) handlePasses(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := principalFrom(r.Context())
	apps, err := s.coreApps(r.Context())
	if err != nil {
		writeErr(w, 503, "Your apps could not be connected.")
		return
	}
	out := struct {
		Passes []pass              `json:"passes"`
		Off    []map[string]string `json:"off,omitempty"`
		Failed []string            `json:"failed,omitempty"`
	}{Passes: []pass{}}
	for _, app := range apps {
		if app.Slug == "hub" || !offersPasses(app) || p.user.Email == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		got, err := s.passesIn(ctx, p.user.Email, app)
		cancel()
		var off *core.LinkError
		switch {
		case errors.As(err, &off):
			if off.Reason == "off_admin" || off.Reason == "off_person" {
				out.Off = append(out.Off, map[string]string{"app": app.Slug, "name": firstNonEmpty(app.Name, app.Slug), "off": linkOffSentence(off.Reason)})
			}
		case err != nil:
			s.log.Warn("passes", "app", app.Slug, "error", err)
			out.Failed = append(out.Failed, app.Slug)
		default:
			out.Passes = append(out.Passes, got...)
		}
	}
	if len(out.Passes) > maxPasses {
		out.Passes = out.Passes[:maxPasses]
	}
	writeJSON(w, http.StatusOK, out)
}

func offersPasses(app coreApp) bool {
	if !passApps[app.Slug] {
		return false
	}
	for _, o := range app.Manifest.Offers {
		if o.Scope == passesScope(app.Slug) {
			return true
		}
	}
	return false
}

// passesIn reads one app's passes with a widget link token (the person's own
// token is not involved) and keeps only what the phone shows.
func (s *Server) passesIn(ctx context.Context, email string, app coreApp) ([]pass, error) {
	tok, err := s.core.ActAs(ctx, email, app.Slug, passesScope(app.Slug))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(tok.URL, "/")+PassesPath, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Accept", "application/json")
	res, err := personalAppHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, nil // an older app: no passes to show
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", app.Slug, res.StatusCode)
	}
	var in struct {
		Passes []struct {
			ID          string `json:"id"`
			Kind        string `json:"kind"`
			KindLabel   string `json:"kind_label"`
			Name        string `json:"name"`
			Issuer      string `json:"issuer"`
			StartsAt    string `json:"starts_at"`
			EndsAt      string `json:"ends_at"`
			Venue       string `json:"venue"`
			Destination string `json:"destination"`
			Seat        string `json:"seat"`
			Gate        string `json:"gate"`
			Ref         string `json:"ref"`
			Holder      string `json:"holder"`
			Color       string `json:"color"`
			CodeFormat  string `json:"code_format"`
			CodeSVG     string `json:"code_svg"`
			URL         string `json:"url"`
		} `json:"passes"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, passesLimit)).Decode(&in); err != nil {
		return nil, fmt.Errorf("%s: %w", app.Slug, err)
	}
	public := strings.TrimRight(firstNonEmpty(tok.PublicURL, app.PublicURL, tok.URL), "/")
	out := []pass{}
	for _, x := range in.Passes {
		p := pass{App: app.Slug, AppName: firstNonEmpty(app.Name, app.Slug), ID: oneLine(x.ID, 100), Kind: oneLine(x.Kind, 40), KindLabel: oneLine(x.KindLabel, 40), Name: oneLine(x.Name, 120),
			Issuer: oneLine(x.Issuer, 120), Venue: oneLine(x.Venue, 120), Destination: oneLine(x.Destination, 120), Seat: oneLine(x.Seat, 40),
			Gate: oneLine(x.Gate, 40), Ref: oneLine(x.Ref, 60), Holder: oneLine(x.Holder, 120), CodeFormat: oneLine(x.CodeFormat, 20), URL: appLink(public, x.URL)}
		if p.ID == "" || p.Name == "" {
			continue
		}
		if passTime.MatchString(x.StartsAt) {
			p.StartsAt = x.StartsAt
		}
		if passTime.MatchString(x.EndsAt) {
			p.EndsAt = x.EndsAt
		}
		if passColor.MatchString(x.Color) {
			p.Color = x.Color
		}
		p.Code = codePicture(x.CodeSVG)
		if out = append(out, p); len(out) == maxPasses {
			break
		}
	}
	return out, nil
}

// codePicture turns the app's SVG barcode into a data: URL for an <img>
// (which runs nothing inside it); anything that is not a plain SVG is dropped.
func codePicture(svg string) string {
	svg = strings.TrimSpace(svg)
	lower := strings.ToLower(svg)
	if svg == "" || len(svg) > maxCodeSVG || !(strings.HasPrefix(lower, "<svg") || strings.HasPrefix(lower, "<?xml")) || !strings.Contains(lower, "<svg") {
		return ""
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}
