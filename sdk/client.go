package till

import (
	"context"
	"crypto/tls"
	"errors"
	"strings"

	paymentv1 "github.com/luminyra/till/api/gen/go/till/payment/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

// KeyPrefix starts every till key.
const KeyPrefix = "till_sk_"

const authorizationKey = "authorization"

// ClientConfig says how a backend reaches till. Its tags let
// github.com/luminyra/conf and TOML decoders fill it.
type ClientConfig struct {
	// Address is till's gRPC address, host:port.
	Address string `toml:"address" json:"address" env:"ADDRESS" required:"true" usage:"till's gRPC address, host:port"`
	// Key is the app's till key, till_sk_.
	Key string `toml:"key" json:"key" env:"KEY" secret:"true" required:"true" usage:"the app's till key, till_sk_"`
	// Insecure connects without TLS, inside a private network only: the key
	// is sent in the clear.
	Insecure bool `toml:"insecure" json:"insecure" env:"INSECURE" usage:"connect without TLS, inside a private network only"`
}

// Client calls till as an app's backend. It is safe for concurrent use.
type Client struct {
	conn *grpc.ClientConn
	// Payments creates, reads, lists, cancels and refunds payments.
	Payments paymentv1.PaymentServiceClient
	// Credits reads, grants and spends customers' prepaid credit.
	Credits paymentv1.CreditServiceClient
	// Subscriptions lists plans, and subscribes customers to them, changes,
	// cancels and resumes their subscriptions and lists their invoices.
	Subscriptions paymentv1.SubscriptionServiceClient
}

// Dial returns a client of the till that cfg names. It connects when first
// used. opts add to the connection, such as interceptors.
func Dial(cfg ClientConfig, opts ...grpc.DialOption) (*Client, error) {
	if cfg.Address == "" {
		return nil, errors.New("till: Address is required")
	}
	if !strings.HasPrefix(cfg.Key, KeyPrefix) {
		return nil, errors.New("till: Key must be a till key, starting with " + KeyPrefix)
	}
	transport := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	if cfg.Insecure {
		transport = insecure.NewCredentials()
	}
	conn, err := grpc.NewClient(cfg.Address, append([]grpc.DialOption{grpc.WithTransportCredentials(transport)}, opts...)...)
	if err != nil {
		return nil, err
	}
	return New(conn, cfg.Key), nil
}

// New returns a client over conn that calls with key. Close closes conn.
func New(conn *grpc.ClientConn, key string) *Client {
	cc := keyed{conn, "Bearer " + key}
	return &Client{conn: conn, Payments: paymentv1.NewPaymentServiceClient(cc), Credits: paymentv1.NewCreditServiceClient(cc),
		Subscriptions: paymentv1.NewSubscriptionServiceClient(cc)}
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// keyed sends the app's key with every call that says of no one else who
// makes it.
type keyed struct {
	cc            *grpc.ClientConn
	authorization string
}

func (k keyed) authorize(ctx context.Context) context.Context {
	if md, _ := metadata.FromOutgoingContext(ctx); len(md.Get(authorizationKey)) == 0 {
		ctx = metadata.AppendToOutgoingContext(ctx, authorizationKey, k.authorization)
	}
	return ctx
}

func (k keyed) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	return k.cc.Invoke(k.authorize(ctx), method, args, reply, opts...)
}

func (k keyed) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	return k.cc.NewStream(k.authorize(ctx), desc, method, opts...)
}

// AsUser makes the calls of the context as the user of a ward access token,
// in place of the app's backend: a user may top up, read their own payments
// and credit, and subscribe themselves to the plans users may choose.
func AsUser(ctx context.Context, accessToken string) context.Context {
	md, _ := metadata.FromOutgoingContext(ctx)
	md = md.Copy()
	md.Set(authorizationKey, "Bearer "+accessToken)
	return metadata.NewOutgoingContext(ctx, md)
}
