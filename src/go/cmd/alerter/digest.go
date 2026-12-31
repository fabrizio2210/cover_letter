package main

import (
	"bytes"
	"fmt"
	"html/template"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
)

type digestData struct {
	AlertName      string
	GeneratedAt    string
	DiscoveryURL   string
	DisplayNew     []*common.JobAlertTrackedJob
	DisplayRetired []*common.JobAlertTrackedJob
	TotalNew       int
	TotalRetired   int
	MoreNew        int
	MoreRetired    int
}

const digestHTMLTemplate = `<!doctype html>
<html>
  <body>
    <h1>Job alert: {{.AlertName}}</h1>
    <p>Generated at {{.GeneratedAt}}.</p>

    <h2>New Jobs ({{.TotalNew}})</h2>
    {{if .DisplayNew}}
    <ul>
      {{range .DisplayNew}}
      <li>
        <a href="{{safeURL .SourceUrl}}">{{.Title}}</a>
        {{if .CompanyName}} at {{.CompanyName}}{{end}}
        {{if .Location}} — {{.Location}}{{end}}
        {{if .WeightedScore}} — score {{printf "%.1f" .WeightedScore}}{{end}}
      </li>
      {{end}}
    </ul>
    {{else}}
    <p>No new matching jobs.</p>
    {{end}}
    {{if .MoreNew}}<p>… and {{.MoreNew}} more new jobs.</p>{{end}}

    <h2>Retired Jobs ({{.TotalRetired}})</h2>
    {{if .DisplayRetired}}
    <ul>
      {{range .DisplayRetired}}
      <li>
        {{if .SourceUrl}}<a href="{{safeURL .SourceUrl}}">{{.Title}}</a>{{else}}{{.Title}}{{end}}
        {{if .CompanyName}} at {{.CompanyName}}{{end}}
        {{if .Location}} — {{.Location}}{{end}}
        — no longer available
      </li>
      {{end}}
    </ul>
    {{else}}
    <p>No tracked jobs retired.</p>
    {{end}}
    {{if .MoreRetired}}<p>… and {{.MoreRetired}} more retired jobs.</p>{{end}}

    <p><a href="{{.DiscoveryURL}}">View matching jobs in Job Discovery</a></p>
  </body>
</html>
`

var parsedDigestHTML = template.Must(template.New("digest-html").Funcs(template.FuncMap{
	"safeURL": safeURL,
}).Parse(digestHTMLTemplate))

func RenderDigest(
	baseURL string,
	alert *common.JobAlert,
	evaluation Evaluation,
	now time.Time,
	maxItems int,
) (subject string, htmlBody string, textBody string, err error) {
	if maxItems <= 0 {
		maxItems = 25
	}
	data := buildDigestData(baseURL, alert, evaluation, now, maxItems)
	alertName := strings.Join(strings.Fields(alert.GetName()), " ")
	switch {
	case len(evaluation.NewJobs) > 0 && len(evaluation.RetiredJobs) > 0:
		subject = fmt.Sprintf("Job alert %q: %d new, %d retired", alertName, len(evaluation.NewJobs), len(evaluation.RetiredJobs))
	case len(evaluation.NewJobs) > 0:
		subject = fmt.Sprintf("Job alert %q: %d new", alertName, len(evaluation.NewJobs))
	default:
		subject = fmt.Sprintf("Job alert %q: %d retired", alertName, len(evaluation.RetiredJobs))
	}

	var htmlBuffer bytes.Buffer
	if err := parsedDigestHTML.Execute(&htmlBuffer, data); err != nil {
		return "", "", "", err
	}
	return subject, htmlBuffer.String(), renderDigestText(data), nil
}

func buildDigestData(
	baseURL string,
	alert *common.JobAlert,
	evaluation Evaluation,
	now time.Time,
	maxItems int,
) digestData {
	remaining := maxItems
	displayNew := []*common.JobAlertTrackedJob{}
	if len(evaluation.NewJobs) > 0 && remaining > 0 {
		take := len(evaluation.NewJobs)
		if take > remaining {
			take = remaining
		}
		displayNew = append(displayNew, evaluation.NewJobs[:take]...)
		remaining -= take
	}
	displayRetired := []*common.JobAlertTrackedJob{}
	if len(evaluation.RetiredJobs) > 0 && remaining > 0 {
		take := len(evaluation.RetiredJobs)
		if take > remaining {
			take = remaining
		}
		displayRetired = append(displayRetired, evaluation.RetiredJobs[:take]...)
		remaining -= take
	}
	return digestData{
		AlertName:      alert.GetName(),
		GeneratedAt:    now.UTC().Format("2006-01-02 15:04 UTC"),
		DiscoveryURL:   buildDiscoveryURL(baseURL, jobfilter.FromProto(alert.GetFilter())),
		DisplayNew:     displayNew,
		DisplayRetired: displayRetired,
		TotalNew:       len(evaluation.NewJobs),
		TotalRetired:   len(evaluation.RetiredJobs),
		MoreNew:        len(evaluation.NewJobs) - len(displayNew),
		MoreRetired:    len(evaluation.RetiredJobs) - len(displayRetired),
	}
}

func buildDiscoveryURL(baseURL string, filter jobfilter.Filter) string {
	values := url.Values{}
	if filter.IdentityID != "" {
		values.Set("identityId", filter.IdentityID)
	}
	if filter.CompanyID != "" {
		values.Set("companyId", filter.CompanyID)
	}
	if filter.Search != "" {
		values.Set("search", filter.Search)
	}
	if filter.ScoreThreshold != 0 {
		values.Set("score_threshold", strconv.FormatFloat(filter.ScoreThreshold, 'f', -1, 64))
	}
	if filter.MinPreferencesMet > 0 {
		values.Set("min_preferences_met", strconv.Itoa(filter.MinPreferencesMet))
	}
	if filter.RemoteOnly {
		values.Set("remote_only", "true")
	}
	if filter.HideClosed {
		values.Set("hide_closed", "true")
	}
	link := strings.TrimRight(baseURL, "/") + "/dashboard/job-discovery"
	if encoded := values.Encode(); encoded != "" {
		link += "?" + encoded
	}
	return link
}

func safeURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "#"
	}
	return raw
}

func renderDigestText(data digestData) string {
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("Job alert: %s\nGenerated at %s\n\n", data.AlertName, data.GeneratedAt))
	builder.WriteString(fmt.Sprintf("New Jobs (%d)\n", data.TotalNew))
	if len(data.DisplayNew) == 0 {
		builder.WriteString("No new matching jobs.\n")
	}
	for _, job := range data.DisplayNew {
		builder.WriteString(formatTextJob(job, false))
	}
	if data.MoreNew > 0 {
		builder.WriteString(fmt.Sprintf("... and %d more new jobs.\n", data.MoreNew))
	}
	builder.WriteString(fmt.Sprintf("\nRetired Jobs (%d)\n", data.TotalRetired))
	if len(data.DisplayRetired) == 0 {
		builder.WriteString("No tracked jobs retired.\n")
	}
	for _, job := range data.DisplayRetired {
		builder.WriteString(formatTextJob(job, true))
	}
	if data.MoreRetired > 0 {
		builder.WriteString(fmt.Sprintf("... and %d more retired jobs.\n", data.MoreRetired))
	}
	builder.WriteString(fmt.Sprintf("\nView matching jobs: %s\n", data.DiscoveryURL))
	return builder.String()
}

func formatTextJob(job *common.JobAlertTrackedJob, retired bool) string {
	line := "- " + strings.Join(strings.Fields(job.GetTitle()), " ")
	if job.GetCompanyName() != "" {
		line += " at " + job.GetCompanyName()
	}
	if job.GetLocation() != "" {
		line += " - " + job.GetLocation()
	}
	if retired {
		line += " - no longer available"
	} else if job.GetWeightedScore() > 0 {
		line += fmt.Sprintf(" - score %.1f", job.GetWeightedScore())
	}
	if link := safeURL(job.GetSourceUrl()); link != "#" {
		line += " (" + link + ")"
	}
	return line + "\n"
}
