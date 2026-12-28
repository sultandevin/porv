package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	protocols "porv/internal/protocol"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

const Usage = "Usage: porv verify --protocol <rules.yaml> --trace <trace.json> [--format text|json]"

func Run(args []string, out, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "conform" {
		return Conform(args[1:], out, stderr)
	}
	format := "text"
	run := func() (int, error) {
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") ||
			len(args) == 2 && args[0] == "verify" && args[1] == "--help" {
			fmt.Fprintln(out, Usage)
			return 0, nil
		}
		if len(args) == 0 || args[0] != "verify" {
			return 2, fmt.Errorf("%s", Usage)
		}
		options := map[string]string{}
		for i := 1; i < len(args); i += 2 {
			flag := args[i]
			if i+1 >= len(args) || (flag != "--protocol" && flag != "--trace" && flag != "--format") ||
				args[i+1] == "" ||
				strings.HasPrefix(args[i+1], "--") ||
				options[flag] != "" {
				return 2, fmt.Errorf("Invalid or duplicate option: %s. %s", flag, Usage)
			}
			options[flag] = args[i+1]
		}
		if f, ok := options["--format"]; ok {
			if f != "text" && f != "json" {
				return 2, fmt.Errorf("Format must be text or json")
			}
			format = f
		}
		if options["--protocol"] == "" || options["--trace"] == "" {
			return 2, fmt.Errorf("%s", Usage)
		}
		source, err := os.ReadFile(options["--protocol"])
		if err != nil {
			return 2, err
		}
		data, err := os.ReadFile(options["--trace"])
		if err != nil {
			return 2, err
		}
		p, err := protocols.ParseProtocol(string(source))
		if err != nil {
			return 2, err
		}
		t, err := traces.ParseTrace(data)
		if err != nil {
			return 2, err
		}
		r := verification.Verify(p, t)
		if _, err = io.WriteString(out, FormatResult(r, format)); err != nil {
			return 2, err
		}
		return map[verification.Status]int{verification.Valid: 0, verification.Invalid: 1, verification.Inconclusive: 3}[r.Status], nil
	}
	code, err := run()
	if err != nil {
		if format == "json" {
			b, _ := JSON(struct {
				Status  string `json:"status"`
				Message string `json:"message"`
			}{"input_error", err.Error()}, false)
			stderr.Write(b)
		} else {
			fmt.Fprintln(stderr, "INPUT ERROR: "+err.Error())
		}
	}
	return code
}
