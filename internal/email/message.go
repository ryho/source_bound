package email

import (
	"fmt"
	"html/template"
	"strings"

	printingpkg "sourcebound/internal/printing"
)

type Message struct {
	Heading, Intro, Title, Details, Body, Button, Link, Footer string
	Shipments                                                  []printingpkg.Shipment
}

var layout = template.Must(template.New("email").Parse(`<!doctype html>
<html lang="en">
<body style="margin:0;background:#f3f1e9;color:#202722;font:16px/1.55 Arial,sans-serif">
<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="background:#f3f1e9">
<tr><td align="center" style="padding:24px 12px">
<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:560px;background:#fcfbf6;border-top:5px solid #285442">
<tr><td style="padding:30px 26px">
<strong style="color:#285442;font-size:18px">Source Bound</strong>
<h1 style="font:32px/1.15 Georgia,serif;color:#285442;margin:24px 0 12px">{{.Heading}}</h1>
<p style="margin:0 0 24px">{{.Intro}}</p>
<div style="border-top:1px solid #d6d7c9;border-bottom:1px solid #d6d7c9;padding:18px 0">
<h2 style="font:24px/1.25 Georgia,serif;margin:0;overflow-wrap:anywhere">{{.Title}}</h2>
<p style="margin:6px 0 0;color:#48594e">{{.Details}}</p>
</div>
<p style="margin:22px 0">{{.Body}}</p>
{{range .Shipments}}<p style="margin:16px 0;overflow-wrap:anywhere">{{.Carrier}}{{if .TrackingNumber}}<br>Tracking number {{.TrackingNumber}}{{end}}
{{range .TrackingURLs}}<br><a href="{{.}}" style="color:#285442;font-weight:bold">Track shipment</a>{{end}}</p>{{end}}
<table role="presentation" cellspacing="0" cellpadding="0">
<tr><td bgcolor="#285442" style="border-radius:4px"><a href="{{.Link}}" style="display:inline-block;padding:13px 22px;color:#ffffff;font-weight:bold;text-decoration:none">{{.Button}}</a></td></tr>
</table>
<p style="font-size:14px;color:#48594e;margin:26px 0 0">{{.Footer}}</p>
</td></tr></table>
</td></tr></table>
</body></html>`))

func (m Message) Render() (string, string, error) {
	var plain strings.Builder
	fmt.Fprintf(&plain, "Source Bound\n\n%s\n\n%s\n\n%s\n%s\n\n%s", m.Heading, m.Intro, m.Title, m.Details, m.Body)
	for _, shipment := range m.Shipments {
		fmt.Fprintf(&plain, "\n\n%s", shipment.Carrier)
		if shipment.TrackingNumber != "" {
			fmt.Fprintf(&plain, "\nTracking number %s", shipment.TrackingNumber)
		}
		for _, link := range shipment.TrackingURLs {
			fmt.Fprintf(&plain, "\nTrack shipment: %s", link)
		}
	}
	fmt.Fprintf(&plain, "\n\n%s: %s\n\n%s", m.Button, m.Link, m.Footer)
	var markup strings.Builder
	err := layout.Execute(&markup, m)
	return plain.String(), markup.String(), err
}
