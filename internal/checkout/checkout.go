package checkout

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"strings"

	"porv/internal/cli"
	protocols "porv/internal/protocol"
	"porv/internal/verification"
)

var Scenarios = []string{
	"healthy",
	"healthy-payment-first",
	"early-shipping",
	"duplicate-shipping",
	"missing-stock",
	"dropped-telemetry",
	"clock-skew",
}

func ValidScenario(s string) bool {
	for _, v := range Scenarios {
		if v == s {
			return true
		}
	}
	return false
}

func Expected(s string) verification.Status {
	switch s {
	case "dropped-telemetry":
		return verification.Inconclusive
	case "early-shipping", "duplicate-shipping", "missing-stock":
		return verification.Invalid
	default:
		return verification.Valid
	}
}

func executeCheckout(ctx context.Context, db *sql.DB, t *Telemetry, input Operation, urls Endpoints) (Receipt, error) {
	if err := mutate(db, "INSERT INTO orders VALUES (?, ?)", input.OrderID, "created"); err != nil {
		return Receipt{}, err
	}
	created := t.Record("order.created", input)
	branch := input
	branch.Predecessors = []string{created}
	completed := []string{}
	if input.Scenario == "missing-stock" {
		paid, err := Post(ctx, urls.Payment, branch)
		if err != nil {
			return Receipt{}, err
		}
		shipping := input
		shipping.Predecessors = []string{paid.EventID}
		shipped, err := Post(ctx, urls.Shipping, shipping)
		if err != nil {
			return Receipt{}, err
		}
		completed = append(completed, shipped.EventID)
	} else if input.Scenario == "early-shipping" {
		stock, err := Post(ctx, urls.Stock, branch)
		if err != nil {
			return Receipt{}, err
		}
		shipping := input
		shipping.Predecessors = []string{stock.EventID}
		shipped, err := Post(ctx, urls.Shipping, shipping)
		if err != nil {
			return Receipt{}, err
		}
		payment := input
		payment.Predecessors = []string{shipped.EventID}
		paid, err := Post(ctx, urls.Payment, payment)
		if err != nil {
			return Receipt{}, err
		}
		completed = []string{shipped.EventID, paid.EventID}
	} else {
		type response struct {
			receipt Receipt
			err     error
		}
		paidCh := make(chan response, 1)
		stockCh := make(chan response, 1)
		go func() { r, e := Post(ctx, urls.Payment, branch); paidCh <- response{r, e} }()
		go func() { r, e := Post(ctx, urls.Stock, branch); stockCh <- response{r, e} }()
		paid, stock := <-paidCh, <-stockCh
		if paid.err != nil {
			return Receipt{}, paid.err
		}
		if stock.err != nil {
			return Receipt{}, stock.err
		}
		shipping := input
		shipping.Predecessors = []string{paid.receipt.EventID, stock.receipt.EventID}
		shipped, err := Post(ctx, urls.Shipping, shipping)
		if err != nil {
			return Receipt{}, err
		}
		completed = append(completed, shipped.EventID)
		if input.Scenario == "duplicate-shipping" {
			shipping.Predecessors = append(shipping.Predecessors, shipped.EventID)
			duplicate, err := Post(ctx, urls.Shipping, shipping)
			if err != nil {
				return Receipt{}, err
			}
			completed = append(completed, duplicate.EventID)
		}
	}
	if err := mutate(db, "UPDATE orders SET status = ? WHERE id = ?", "completed", input.OrderID); err != nil {
		return Receipt{}, err
	}
	input.Predecessors = completed
	return Receipt{t.Record("order.completed", input)}, nil
}

func initializeCheckout(db *sql.DB) error {
	_, err := db.Exec("CREATE TABLE orders (id TEXT PRIMARY KEY, status TEXT NOT NULL) STRICT")
	return err
}

//go:embed protocol.yaml
var checkoutProtocol string

// Protocol returns the protocol used by the controlled checkout scenarios.
func Protocol() (protocols.Protocol, error) { return protocols.ParseProtocol(checkoutProtocol) }

func Command(ctx context.Context, args []string) int {
	if handled, err := ServiceCommand(ctx, args); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		return 0
	}
	if len(args) == 1 && args[0] == "--help" {
		fmt.Printf("Usage: checkout-demo [--scenario %s] [--output directory]\n", strings.Join(Scenarios, "|"))
		return 0
	}
	scenario, output := "healthy", ".demo-runs"
	seen := map[string]bool{}
	for i := 0; i < len(args); i += 2 {
		if i+1 >= len(args) || seen[args[i]] {
			fmt.Fprintln(os.Stderr, "Invalid or duplicate arguments; use --help")
			return 2
		}
		seen[args[i]] = true
		switch args[i] {
		case "--scenario":
			scenario = args[i+1]
		case "--output":
			output = args[i+1]
		default:
			fmt.Fprintln(os.Stderr, "Unknown option: "+args[i])
			return 2
		}
	}
	r, err := Run(ctx, scenario, output, DefaultLaunch())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Print(cli.FormatResult(r.Result, "text"))
	fmt.Println("Artifacts: " + r.Directory)
	if r.Result.Status != Expected(scenario) {
		return 1
	}
	return 0
}
