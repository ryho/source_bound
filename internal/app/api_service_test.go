package app

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	apiv1 "sourcebound/api/v1"
	checkoutpkg "sourcebound/internal/checkout"
	fulfillmentpkg "sourcebound/internal/fulfillment"
)

func TestServiceRoutes(t *testing.T) {
	mux := apiMux(&application{adminPassword: "test", checkout: &checkoutpkg.CheckoutConfig{Lulu: &fulfillmentpkg.LuluConfig{}}})
	paths := strings.NewReplacer("{$}", "", "{id}", "example", "{number}", "1", "{file}", "cover.pdf")
	seen := map[string]bool{}
	for i := 0; i < apiMethods.Len(); i++ {
		method := apiMethods.Get(i)
		pattern := apiRoute(method.Name())
		verb, path, ok := strings.Cut(pattern, " ")
		if !ok || seen[pattern] {
			t.Fatalf("%s: missing or duplicate route %q", method.Name(), pattern)
		}
		seen[pattern] = true
		req := httptest.NewRequest(verb, paths.Replace(path), nil)
		if _, got := mux.Handler(req); got != pattern {
			t.Errorf("%s: registered %q, want %q", method.Name(), got, pattern)
		}
	}
}

func TestProtoFormSources(t *testing.T) {
	r := httptest.NewRequest("POST", "/example?volume=9&copies=7", strings.NewReader("id=other&volume=2&volume=1&print_option=standard-matte"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", "example")
	var form apiv1.PrintRequest
	if err := bindForm(r, &form); err != nil {
		t.Fatal(err)
	}
	if form.Id != "example" || form.Copies != "" || !slices.Equal(form.Volume, []string{"2", "1"}) || form.PrintOption != "standard-matte" {
		t.Fatal(&form)
	}
}

func TestProtoJSONBrowserFields(t *testing.T) {
	for _, tc := range []struct {
		message  proto.Message
		field    string
		expected string
	}{
		{&apiv1.FeaturedBooks{}, "prints", "[]"},
		{&apiv1.OrderView{}, "refresh", "false"},
		{&apiv1.CheckoutQuote{}, "taxCents", `"0"`},
	} {
		w := httptest.NewRecorder()
		writeFrontendJSON(w, tc.message)
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		if got := string(fields[tc.field]); got != tc.expected {
			t.Errorf("%s: got %s, want %s", tc.field, got, tc.expected)
		}
	}
}
