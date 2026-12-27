package app

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Form field names are the proto names. Only the route may supply id and
// only the POST body may supply form values, including the review token.
func bindForm(r *http.Request, message proto.Message) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	m := message.ProtoReflect()
	fields := m.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		name := string(field.Name())
		if name == "id" {
			m.Set(field, protoreflect.ValueOfString(r.PathValue(name)))
		} else if field.IsList() {
			for _, v := range r.PostForm[name] {
				m.Mutable(field).List().Append(protoreflect.ValueOfString(v))
			}
		} else {
			m.Set(field, protoreflect.ValueOfString(r.PostForm.Get(name)))
		}
	}
	return nil
}

type reviewForm interface {
	proto.Message
	GetReviewToken() string
}
