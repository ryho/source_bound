package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

// The encrypted bundle is read once at application startup, never copied into
// Lambda's environment configuration, template parameters, or process environment.
func paymentMode(setting func(string) string) (string, error) {
	switch mode := setting("SOURCEBOUND_PAYMENT_MODE"); mode {
	case "", "sandbox":
		return "sandbox", nil
	case "live":
		return mode, nil
	default:
		return "", errors.New("SOURCEBOUND_PAYMENT_MODE must be sandbox or live")
	}
}

func applicationSettings(ctx context.Context) (func(string) string, error) {
	return settingsWithSecrets(ctx, os.Getenv, func(ctx context.Context, name string) (string, error) {
		cfg, err := config.LoadDefaultConfig(ctx)
		if err != nil {
			return "", errors.New("could not configure payment credential access")
		}
		result, err := ssm.NewFromConfig(cfg).GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name), WithDecryption: aws.Bool(true)})
		if err != nil || result.Parameter == nil {
			return "", errors.New("could not read the payment credential parameter")
		}
		if result.Parameter.Type != "SecureString" {
			return "", errors.New("payment credentials must use an encrypted SecureString parameter")
		}
		return aws.ToString(result.Parameter.Value), nil
	})
}

func settingsWithSecrets(ctx context.Context, base func(string) string, read func(context.Context, string) (string, error)) (func(string) string, error) {
	mode, err := paymentMode(base)
	if err != nil {
		return nil, err
	}
	name := base("SOURCEBOUND_SANDBOX_SECRETS_PARAMETER")
	if mode == "live" {
		if name != "" {
			return nil, errors.New("live deployments cannot load sandbox credentials")
		}
		name = base("SOURCEBOUND_LIVE_SECRETS_PARAMETER")
		if base("SOURCEBOUND_PAYMENTS_ENABLED") == "true" && name != "/sourcebound/live/credentials" {
			return nil, errors.New("live payments require the separate encrypted live credential parameter")
		}
	}
	if name == "" {
		return base, nil
	}
	if !strings.HasPrefix(name, "/") {
		return nil, errors.New("payment credential parameter must be an absolute Parameter Store path")
	}
	data, err := read(ctx, name)
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	if err := json.Unmarshal([]byte(data), &values); err != nil {
		return nil, errors.New("payment credential parameter must contain a JSON string map")
	}
	keys := []string{}
	if base("SOURCEBOUND_PAYMENTS_ENABLED") == "true" {
		keys = append(keys, "STRIPE_SECRET_KEY", "STRIPE_WEBHOOK_SECRET", "LULU_CLIENT_KEY", "LULU_CLIENT_SECRET")
	}
	if base("SOURCEBOUND_ADMIN_ENABLED") == "true" {
		keys = append(keys, "SOURCEBOUND_ADMIN_PASSWORD")
	}
	overrides := map[string]string{}
	for _, key := range keys {
		if values[key] == "" {
			return nil, errors.New("payment credential parameter is missing a required setting: " + key)
		}
		overrides[key] = values[key]
	}
	return func(key string) string {
		if value, ok := overrides[key]; ok {
			return value
		}
		return base(key)
	}, nil
}
