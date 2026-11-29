package commands

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc/credentials"

	"github.com/adrien19/nzovu/client"
	"github.com/adrien19/nzovu/cmd/nzovu/outputs"
	"github.com/adrien19/nzovu/internal/runtimeenv"
)

// ClientOptions holds configuration for the Nzovu client
type ClientOptions struct {
	Server   string
	APIKey   string
	Insecure bool
	CertFile string
	KeyFile  string
	CAFile   string
	Timeout  time.Duration
	Verbose  bool
}

// GetClientOptions extracts client options from cobra command flags
func GetClientOptions(cmd *cobra.Command) (*ClientOptions, error) {
	server, _ := cmd.Flags().GetString("server")
	apiKey, err := cmd.Flags().GetString("api-key")
	if err != nil {
		return nil, fmt.Errorf("read --api-key: %w", err)
	}
	if apiKey == "" {
		apiKey = runtimeenv.Get("NZOVU_API_KEY")
	}
	insecure, _ := cmd.Flags().GetBool("insecure")
	certFile, _ := cmd.Flags().GetString("cert-file")
	keyFile, _ := cmd.Flags().GetString("key-file")
	caFile, _ := cmd.Flags().GetString("ca-file")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	verbose, _ := cmd.Flags().GetBool("verbose")

	return &ClientOptions{
		Server:   server,
		APIKey:   apiKey,
		Insecure: insecure,
		CertFile: certFile,
		KeyFile:  keyFile,
		CAFile:   caFile,
		Timeout:  timeout,
		Verbose:  verbose,
	}, nil
}

// GetOutputFormat extracts output format from cobra command flags
func GetOutputFormat(cmd *cobra.Command) outputs.OutputFormat {
	output, _ := cmd.Flags().GetString("output")
	switch output {
	case "json":
		return outputs.OutputJSON
	case "yaml":
		return outputs.OutputYAML
	default:
		return outputs.OutputTable
	}
}

// CreateClient creates a new Nzovu client with the given options
func CreateClient(opts *ClientOptions) (*client.NzovuClient, error) {
	// Create client options with default values
	clientOpts := client.ClientOptions{
		APIKey:              opts.APIKey,
		MaxRetries:          client.DefaultMaxRetries,
		InitialBackoff:      client.DefaultInitialBackoff,
		MaxBackoff:          client.DefaultMaxBackoff,
		MaxHeartBeatWorkers: client.DefaultMaxHeartBeatWorkers,
	}

	if opts.Insecure {
		clientOpts.Insecure = true
	} else {
		tlsConfig, err := cliTLSConfig(opts)
		if err != nil {
			return nil, err
		}
		clientOpts.TLSCredentials = credentials.NewTLS(tlsConfig)
	}

	if opts.Timeout > 0 {
		clientOpts.DefaultRPCTimeout = opts.Timeout
	}
	log.Printf("Connecting to server at %s (insecure=%v)", opts.Server, opts.Insecure)
	// Create the client
	return client.NewNzovuClient(opts.Server, clientOpts)
}

// cliTLSConfig trusts --ca-file when given, so private CAs work without
// falling back to --insecure, and presents client certificates for mTLS.
func cliTLSConfig(opts *ClientOptions) (*tls.Config, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}

	if opts.CertFile != "" && opts.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(opts.CertFile, opts.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("failed to load client certificates: %w", err)
		}
		tlsConfig.Certificates = []tls.Certificate{cert}
	}

	if opts.CAFile != "" {
		caPEM, err := os.ReadFile(opts.CAFile)
		if err != nil {
			return nil, fmt.Errorf("failed to read CA certificate: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("failed to parse CA certificate %s", opts.CAFile)
		}
		tlsConfig.RootCAs = pool
	}

	return tlsConfig, nil
}

// WithClient is a helper function that creates a client and passes it to a function
func WithClient(cmd *cobra.Command, fn func(*client.NzovuClient) error) error {
	opts, err := GetClientOptions(cmd)
	if err != nil {
		return fmt.Errorf("failed to get client options: %w", err)
	}

	client, err := CreateClient(opts)
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}
	defer client.Close()

	return fn(client)
}

// CreateContext creates a context with timeout if specified
func CreateContext(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	timeout, _ := cmd.Flags().GetDuration("timeout")
	if timeout > 0 {
		return context.WithTimeout(context.Background(), timeout)
	}
	return context.WithCancel(context.Background())
}
