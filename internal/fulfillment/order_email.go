package fulfillment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/mail"
	"net/url"
	"strings"
	"time"

	storepkg "sourcebound/internal/store"
)

type orderMessage struct {
	Subject, Summary, Link string
	Order                  storepkg.StoredRecord
	Shipping               bool
}

var orderEmailTemplate = template.Must(template.New("order").Parse(`<!doctype html>
<html lang="en"><body style="font:16px/1.55 Arial,sans-serif;color:#202722">
<div style="max-width:560px;margin:auto;padding:24px">
<strong style="color:#285442">Source Bound</strong>
<h1 style="font:30px Georgia,serif">{{.Subject}}</h1>
<p>{{.Summary}}</p>
<p>Order {{.Order.ID}}</p>
{{if .Shipping}}{{range .Order.Shipments}}
<p>{{.Carrier}} {{if .TrackingNumber}}<br>Tracking number {{.TrackingNumber}}{{end}}
{{range .TrackingURLs}}<br><a href="{{.}}" style="color:#285442">Track shipment</a>{{end}}</p>
{{end}}{{end}}
<p style="margin:28px 0"><a style="background:#285442;color:white;padding:12px 20px;border-radius:4px;text-decoration:none" href="{{.Link}}">View order</a></p>
<p style="font-size:14px">Keep this link private. Anyone with it can view your order.</p>
</div></body></html>`))

func (jobs *Service) orderMessage(order storepkg.StoredRecord) orderMessage {
	msg := orderMessage{Order: order, Shipping: order.ConfirmationSentAt != 0,
		Link: jobs.PublicURL + "/order.html?id=" + url.QueryEscape(order.ID) + "#token=" + url.QueryEscape(order.OrderViewToken)}
	if msg.Shipping {
		msg.Subject = "Your Source Bound order has shipped"
		msg.Summary = "Lulu has shipped your order."
	} else {
		msg.Subject = "Your Source Bound order is confirmed"
		paid := order.LocalPayment()
		if paid == "" {
			paid = fmt.Sprintf("$%d.%02d", order.Total/100, order.Total%100)
		}
		msg.Summary = fmt.Sprintf("Thank you for your order. We received your payment of %s. Use your private order link to check printing and shipping updates.", paid)
	}
	return msg
}

func (msg orderMessage) render() (string, string, error) {
	var plain strings.Builder
	fmt.Fprintf(&plain, "%s\n\n%s\n\nOrder %s\n", msg.Subject, msg.Summary, msg.Order.ID)
	if msg.Shipping {
		for _, shipment := range msg.Order.Shipments {
			fmt.Fprintf(&plain, "\n%s\n", shipment.Carrier)
			if shipment.TrackingNumber != "" {
				fmt.Fprintf(&plain, "Tracking number %s\n", shipment.TrackingNumber)
			}
			for _, link := range shipment.TrackingURLs {
				fmt.Fprintf(&plain, "Track shipment: %s\n", link)
			}
		}
	}
	fmt.Fprintf(&plain, "\nView order: %s\n\nKeep this link private. Anyone with it can view your order.", msg.Link)
	var html bytes.Buffer
	err := orderEmailTemplate.Execute(&html, msg)
	return plain.String(), html.String(), err
}

// The lease survives a worker crash. A successful send followed by a failed
// database write can still cause a duplicate on retry, as with other notices.
func (jobs *Service) SendOrderEmail(ctx context.Context, id string, send func(context.Context, string, string, string, string, string) error) error {
	if jobs.OrderEmailFrom == "" {
		return nil
	}
	var order storepkg.StoredRecord
	err := jobs.Store.Update(ctx, "order", id, func(r *storepkg.StoredRecord) error {
		now := time.Now()
		if r.PendingEmail() == "" || r.EmailClaimUntil > now.Unix() {
			return storepkg.ErrConflict
		}
		r.EmailClaimUntil = now.Add(2 * time.Minute).Unix()
		order = *r
		return nil
	})
	if errors.Is(err, storepkg.ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	address, err := mail.ParseAddress(order.CustomerEmail)
	if err != nil || address.Address != order.CustomerEmail || order.OrderViewToken == "" {
		return errors.New("invalid order email recipient or link")
	}
	msg := jobs.orderMessage(order)
	plain, html, err := msg.render()
	if err != nil {
		return errors.New("could not render order email")
	}
	if err := send(ctx, jobs.OrderEmailFrom, order.CustomerEmail, msg.Subject, plain, html); err != nil {
		return err
	}
	return jobs.Store.Update(ctx, "order", id, func(r *storepkg.StoredRecord) error {
		if r.EmailClaimUntil != order.EmailClaimUntil {
			return storepkg.ErrConflict
		}
		r.EmailClaimUntil = 0
		if msg.Shipping {
			r.ShippingSentAt = time.Now().Unix()
			r.CustomerEmail = ""
		} else {
			r.ConfirmationSentAt = time.Now().Unix()
		}
		return nil
	})
}
