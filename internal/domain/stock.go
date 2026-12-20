// Package domain defines the portable inputs shared by the import and evaluation paths.
package domain

// Stock represents one listing and its dated normalized inputs.
type Stock struct {
	// UniqueTicker is set by a single-company import after checking the full
	// SEC index. The cache records it in the scope of the saved snapshot.
	UniqueTicker bool `json:"-"`

	Ticker    string            `json:"ticker"`
	Name      string            `json:"name"`
	CIK       string            `json:"cik"`
	Price     string            `json:"price"`
	PriceDate string            `json:"price_date"`
	End       string            `json:"end"`
	Excluded  string            `json:"excluded,omitempty"`
	Warnings  []string          `json:"warnings,omitempty"`
	Inputs    map[string]string `json:"inputs,omitempty"`
	Sources   map[string][]Fact `json:"sources,omitempty"`
}

// Fact identifies an original filing observation, before arithmetic.
type Fact struct {
	Tag   string `json:"tag"`
	Unit  string `json:"unit"`
	Value string `json:"value"`
	Start string `json:"start,omitempty"`
	End   string `json:"end"`
	Filed string `json:"filed"`
	Form  string `json:"form"`
	Accn  string `json:"accession"`
	FY    int    `json:"fy,omitempty"`
	FP    string `json:"fp,omitempty"`
}

// Split records a verified share change on its execution date.
type Split struct {
	Date string
	From string
	To   string
}
