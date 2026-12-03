package app

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
)

// apiTLSConfigError wraps only fixed, redacted startup errors from LoadTLS.
type apiTLSConfigError struct{ error }

func parseAPITLSFlags(options *httpserver.TLSOptions, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("framework-api", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	// Register empty help defaults before applying environment defaults so help
	// and parse errors never echo configured paths or raw arguments.
	var parsed httpserver.TLSOptions
	flags.StringVar(&parsed.CertFile, "tls-cert", "", "Server certificate PEM file (HTTP_TLS_CERT_FILE)")
	flags.StringVar(&parsed.KeyFile, "tls-key", "", "Server private key PEM file (HTTP_TLS_KEY_FILE)")
	flags.StringVar(&parsed.ClientCAFile, "client-ca", "", "Client CA PEM file for mutual TLS (HTTP_TLS_CLIENT_CA_FILE)")
	flags.StringVar(&parsed.MinVersion, "tls-min-version", "", "Minimum server TLS version, 1.3 by default (HTTP_TLS_MIN_VERSION)")
	parsed = *options
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		flags.SetOutput(output)
		fmt.Fprintln(output, "Usage of framework-api:")
		flags.PrintDefaults()
		return err
	} else if err != nil || flags.NArg() != 0 {
		return errors.New("invalid API arguments; see -help")
	}
	*options = parsed
	return nil
}
