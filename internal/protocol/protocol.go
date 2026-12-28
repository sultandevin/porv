package protocol

type EventMatch struct {
	Match struct {
		Name string `json:"name" yaml:"name"`
	} `json:"match" yaml:"match"`
}
type Rule struct {
	ID             string `json:"id"                        yaml:"id"`
	Before         string `json:"before,omitempty"          yaml:"before,omitempty"`
	After          string `json:"after,omitempty"           yaml:"after,omitempty"`
	Event          string `json:"event,omitempty"           yaml:"event,omitempty"`
	MaxOccurrences *int64 `json:"max_occurrences,omitempty" yaml:"max_occurrences,omitempty"`
}
type Protocol struct {
	Name        string `json:"name"        yaml:"name"`
	Correlation struct {
		Attribute string `json:"attribute" yaml:"attribute"`
	} `json:"correlation" yaml:"correlation"`
	Events map[string]EventMatch `json:"events"      yaml:"events"`
	Rules  []Rule                `json:"rules"       yaml:"rules"`
}
