package checkout

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"
)

type Operation struct {
	OrderID      string   `json:"orderId"`
	TraceID      string   `json:"traceId"`
	Predecessors []string `json:"predecessors"`
	Scenario     string   `json:"scenario"`
}
type Receipt struct {
	EventID string `json:"eventId"`
}
type Endpoints struct {
	Payment  string `json:"payment"`
	Stock    string `json:"stock"`
	Shipping string `json:"shipping"`
}
type Ready struct {
	URL string `json:"url"`
}

var uuidPattern = regexp.MustCompile(
	`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`,
)

var (
	tracePattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	eventPattern = regexp.MustCompile(`^[0-9a-f]{32}:[0-9a-f]{16}$`)
)

func (o Operation) Validate() error {
	if !uuidPattern.MatchString(o.OrderID) || !tracePattern.MatchString(o.TraceID) || o.Predecessors == nil ||
		!ValidScenario(o.Scenario) {
		return fmt.Errorf("Invalid operation")
	}
	for _, id := range o.Predecessors {
		if !eventPattern.MatchString(id) {
			return fmt.Errorf("Invalid predecessor ID")
		}
	}
	return nil
}

func decode(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("Expected one JSON value")
	}
	return nil
}

func Post(ctx context.Context, url string, input Operation) (Receipt, error) {
	var receipt Receipt
	if err := input.Validate(); err != nil {
		return receipt, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	data, _ := json.Marshal(input)
	req, err := http.NewRequestWithContext(ctx, "POST", url+"/execute", bytes.NewReader(data))
	if err != nil {
		return receipt, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return receipt, err
	}
	defer response.Body.Close()
	data, err = io.ReadAll(response.Body)
	if err != nil {
		return receipt, err
	}
	if response.StatusCode != 200 {
		return receipt, fmt.Errorf("%s: %s", url, data)
	}
	if err = decode(data, &receipt); err != nil {
		return receipt, err
	}
	if !eventPattern.MatchString(receipt.EventID) {
		return receipt, fmt.Errorf("Invalid receipt")
	}
	return receipt, nil
}
