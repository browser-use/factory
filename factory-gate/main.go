package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-lambda-go/lambdaurl"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

func main() {
	listen := flag.String("listen", "", "run a local HTTP server with an in-memory store")
	state := flag.String("state", "", "with -listen, keep the store and signing key in this directory so they survive a restart")
	mint := flag.String("mint-link", "", "with -state, print a one-time sign-in link for this staff email at GATE_ORIGIN and exit")
	flag.Parse()
	if *mint != "" {
		link, err := mintFromState(*state, *mint)
		if err != nil {
			slog.Error("factory-gate -mint-link", "error", err)
			os.Exit(1)
		}
		fmt.Println(link)
		return
	}
	if *state != "" && *listen == "" {
		slog.Error("factory-gate stopped", "error", "-state needs -listen")
		os.Exit(2)
	}
	if err := run(*listen, *state); err != nil {
		slog.Error("factory-gate stopped", "error", err)
		os.Exit(1)
	}
}

func run(listen, state string) error {
	cfg, err := readConfig(listen != "")
	if err != nil {
		return err
	}
	ctx := context.Background()
	var db store
	var signer forwardSigner
	if listen == "" && cfg.approvalKey == "" {
		return errors.New("GATE_APPROVAL_KEY is required in Lambda")
	}
	if listen == "" || cfg.frontdeskTokenParam != "" || cfg.testMintKeyParam != "" {
		startup, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		awsCfg, err := awsconfig.LoadDefaultConfig(startup)
		if err != nil {
			return err
		}
		parameters := ssm.NewFromConfig(awsCfg)
		if err := readTestMintKey(startup, &cfg, parameters); err != nil {
			return err
		}
		if cfg.frontdeskTokenParam != "" {
			out, err := parameters.GetParameter(startup, &ssm.GetParameterInput{
				Name: aws.String(cfg.frontdeskTokenParam), WithDecryption: aws.Bool(true),
			})
			if err != nil {
				return fmt.Errorf("reading gate Front desk token: %w", err)
			}
			if out.Parameter == nil || out.Parameter.Type != types.ParameterTypeSecureString || aws.ToString(out.Parameter.Value) == "" {
				return errors.New("gate Front desk token must be a nonempty SSM SecureString")
			}
			cfg.frontdeskToken = aws.ToString(out.Parameter.Value)
		}
		if listen == "" {
			if err := readGoogleSecret(startup, &cfg, parameters); err != nil {
				return err
			}
			signer, err = newKMSSigner(startup, kms.NewFromConfig(awsCfg), cfg.approvalKey)
			if err != nil {
				return err
			}
			db = &dynamo{client: dynamodb.NewFromConfig(awsCfg), table: cfg.table}
		}
	}
	if cfg.frontdeskToken != "" && cfg.frontdeskToken == cfg.googleSecret {
		return errors.New("gate Front desk token must be distinct from the Google secret")
	}
	if listen != "" {
		if signer, db, err = openLocal(ctx, state, cfg.admins); err != nil {
			return err
		}
	}
	if listen != "" && state != "" {
		if cfg.linkKey, err = loadLinkKey(state, true); err != nil {
			return err
		}
		// -mint-link reads the origin from here, so it needs nothing but the directory
		if err := writePrivate(filepath.Join(state, originFile), []byte(cfg.origin)); err != nil {
			return err
		}
	}
	if cfg.googleClient == "" && cfg.linkKey == nil {
		return errors.New("a local gate needs GATE_GOOGLE_CLIENT_ID or -state, which turns on sign-in links")
	}
	var provider *google
	if cfg.googleClient != "" {
		provider = newGoogle(ctx, cfg, &http.Client{Timeout: 10 * time.Second})
	}
	gate, err := newGate(cfg, db, provider)
	if err != nil {
		return err
	}
	gate.signer = signer
	if listen != "" {
		server := &http.Server{Addr: listen, Handler: gate, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
			WriteTimeout: 25 * time.Second, IdleTimeout: 30 * time.Second}
		return server.ListenAndServe()
	}
	lambda.StartHandlerFunc(lambdaURL(gate))
	return nil
}

func readGoogleSecret(ctx context.Context, cfg *config, client *ssm.Client) error {
	output, err := client.GetParameters(ctx, &ssm.GetParametersInput{
		Names: []string{cfg.googleParam}, WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return fmt.Errorf("reading gate Google secret: %w", err)
	}
	for _, param := range output.Parameters {
		if aws.ToString(param.Name) == cfg.googleParam && param.Type == types.ParameterTypeSecureString && aws.ToString(param.Value) != "" {
			cfg.googleSecret = aws.ToString(param.Value)
			return nil
		}
	}
	return errors.New("gate Google secret must be a nonempty SSM SecureString")
}

type parameterReader interface {
	GetParameter(context.Context, *ssm.GetParameterInput, ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)
}

func readTestMintKey(ctx context.Context, cfg *config, client parameterReader) error {
	if cfg.environment != "staging" || cfg.testMintKeyParam == "" {
		return nil
	}
	out, err := client.GetParameter(ctx, &ssm.GetParameterInput{
		Name: aws.String(cfg.testMintKeyParam), WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return fmt.Errorf("reading gate test mint key: %w", err)
	}
	if out.Parameter == nil || out.Parameter.Type != types.ParameterTypeSecureString || aws.ToString(out.Parameter.Value) == "" {
		return errors.New("gate test mint key must be a nonempty SSM SecureString")
	}
	cfg.testMintKey = aws.ToString(out.Parameter.Value)
	return nil
}

func lambdaURL(handler http.Handler) func(context.Context, *events.LambdaFunctionURLRequest) (*events.LambdaFunctionURLStreamingResponse, error) {
	invoke := lambdaurl.Wrap(http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		event, _ := lambdaurl.RequestFromContext(incoming.Context())
		if len(event.Cookies) > 0 {
			incoming.Header.Set("Cookie", strings.Join(event.Cookies, "; "))
		}
		incoming.URL.RawQuery = event.RawQueryString
		incoming.URL.Fragment, incoming.URL.RawFragment = "", ""
		handler.ServeHTTP(writer, incoming)
	}))
	return func(ctx context.Context, event *events.LambdaFunctionURLRequest) (*events.LambdaFunctionURLStreamingResponse, error) {
		if validLambdaEvent(event) {
			if response, err := invoke(ctx, event); err == nil {
				return response, nil
			}
		}
		return &events.LambdaFunctionURLStreamingResponse{StatusCode: http.StatusBadRequest, Body: strings.NewReader("invalid HTTP event")}, nil
	}
}

func validLambdaEvent(event *events.LambdaFunctionURLRequest) bool {
	if event == nil || event.Version != "2.0" || !strings.HasPrefix(event.RawPath, "/") || strings.HasPrefix(event.RawPath, "//") ||
		strings.ContainsAny(event.RawPath, "?#") || event.RequestContext.HTTP.Method == "" {
		return false
	}
	if !event.IsBase64Encoded {
		return true
	}
	_, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(event.Body)))
	return err == nil
}

// openLocal makes a local gate's signer and store, kept in the state directory when one is given, and adds each admin
// who has no account yet as active staff.
func openLocal(ctx context.Context, state string, admins map[string]bool) (_ forwardSigner, _ store, err error) {
	var key ed25519.PrivateKey
	db := newMemory()
	if state != "" {
		var lock *os.File
		if lock, err = openStateDir(state); err != nil {
			return nil, nil, err
		}
		defer func() { // err is the result: closes the lock on any failure below, the seeding included
			if err != nil {
				_ = lock.Close()
			}
		}()
		if key, err = loadSigningKey(state); err != nil {
			return nil, nil, err
		}
		if db, err = loadMemory(state, time.Now()); err != nil {
			return nil, nil, err
		}
		db.lock = lock
	}
	signer, err := newLocalSigner(key)
	if err != nil {
		return nil, nil, err
	}
	for email := range admins {
		existing, err := db.get(ctx, accountKey(email))
		if err != nil {
			return nil, nil, err
		}
		if existing.version != "" {
			continue // keeps their passkeys; an admin removed from staff stays removed
		}
		update, err := write(accountKey(email), makeAccount(email, email, "local bootstrap", time.Now().UTC()), time.Time{})
		if err != nil {
			return nil, nil, err
		}
		if err := db.apply(ctx, update); err != nil {
			return nil, nil, err
		}
	}
	return signer, db, nil
}

// mintFromState makes the link for email from the sign-in key and origin a gate started with -state left in it.
func mintFromState(state, email string) (string, error) {
	if state == "" {
		return "", errors.New("-mint-link needs -state, the gate's state directory")
	}
	key, err := loadLinkKey(state, false)
	if err != nil {
		return "", fmt.Errorf("start the gate with -state %s first: %w", state, err)
	}
	origin, err := readPrivate(filepath.Join(state, originFile))
	if err != nil {
		return "", fmt.Errorf("start the gate with -state %s first: %w", state, err)
	}
	return mintLink(key, string(origin), email, time.Now())
}
