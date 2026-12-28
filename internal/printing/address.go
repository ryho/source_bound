package printing

type LuluAddress struct {
	Name     string `json:"name"`
	Street1  string `json:"street1"`
	Street2  string `json:"street2,omitempty"`
	City     string `json:"city"`
	State    string `json:"state_code,omitempty"`
	Country  string `json:"country_code"`
	Postcode string `json:"postcode,omitempty"`
	Phone    string `json:"phone_number"`
	Email    string `json:"email"`
}
