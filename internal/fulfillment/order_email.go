package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"time"

	emailpkg "sourcebound/internal/email"
	storepkg "sourcebound/internal/store"
)

type orderMessage struct {
	Subject, Summary, Link string
	Order                  storepkg.StoredRecord
	Shipping               bool
}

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
		msg.Summary = fmt.Sprintf("Thank you for your order. We received your payment of %s.", paid)
	}
	return msg
}

func (msg orderMessage) render() (string, string, error) {
	title := msg.Order.Options.BookTitle
	if title == "" {
		title = msg.Order.Repository
	}
	if title == "" {
		title = "Your printed book"
	}
	message := emailpkg.Message{
		Heading: "Your order is confirmed", Intro: msg.Summary, Title: title,
		Details: "Order " + msg.Order.ID,
		Body:    "Use your order page to check printing and shipping updates.",
		Button:  "View order", Link: msg.Link,
		Footer: "Keep this link private. Anyone with it can view your order.",
	}
	if msg.Shipping {
		message.Heading = "Your order has shipped"
		message.Body = "View your order for the latest shipment details."
		message.Shipments = msg.Order.Shipments
	}
	return message.Render()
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
