package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
)

type forwardSigner interface {
	sign(context.Context, []byte) ([]byte, error)
	publicKey() forwardPublicKey
}

type forwardPublicKey struct {
	ID        string `json:"id"`
	PublicKey string `json:"public_key"`
}

type kmsSigningClient interface {
	GetPublicKey(context.Context, *kms.GetPublicKeyInput, ...func(*kms.Options)) (*kms.GetPublicKeyOutput, error)
	Sign(context.Context, *kms.SignInput, ...func(*kms.Options)) (*kms.SignOutput, error)
}

type kmsSigner struct {
	client kmsSigningClient
	keyID  *string
	public forwardPublicKey
}

func newKMSSigner(ctx context.Context, client kmsSigningClient, keyID string) (*kmsSigner, error) {
	out, err := client.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: aws.String(keyID)})
	if err != nil {
		return nil, fmt.Errorf("reading gate KMS public key: %w", err)
	}
	const idLength = 12
	resolvedID := aws.ToString(out.KeyId)
	if out.KeySpec != types.KeySpecEccNistEdwards25519 || out.KeyUsage != types.KeyUsageTypeSignVerify ||
		!slices.Contains(out.SigningAlgorithms, types.SigningAlgorithmSpecEd25519Sha512) ||
		len(out.PublicKey) == 0 || len(resolvedID) < idLength {
		return nil, errors.New("GATE_APPROVAL_KEY must be an Ed25519 KMS signing key")
	}
	public := forwardPublicKey{ID: resolvedID[len(resolvedID)-idLength:], PublicKey: base64.StdEncoding.EncodeToString(out.PublicKey)}
	return &kmsSigner{client: client, keyID: out.KeyId, public: public}, nil
}

func (signer *kmsSigner) sign(ctx context.Context, message []byte) ([]byte, error) {
	out, err := signer.client.Sign(ctx, &kms.SignInput{
		KeyId: signer.keyID, Message: message, MessageType: types.MessageTypeRaw,
		SigningAlgorithm: types.SigningAlgorithmSpecEd25519Sha512,
	})
	if err != nil {
		return nil, err
	}
	return out.Signature, nil
}

func (signer *kmsSigner) publicKey() forwardPublicKey { return signer.public }

type localSigner struct {
	key    ed25519.PrivateKey
	public forwardPublicKey
}

// newLocalSigner signs with key, or with a new key that lasts until the process exits when key is nil.
func newLocalSigner(key ed25519.PrivateKey) (*localSigner, error) {
	if key == nil {
		var err error
		if _, key, err = ed25519.GenerateKey(rand.Reader); err != nil {
			return nil, err
		}
	}
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(der)
	public := forwardPublicKey{ID: hex.EncodeToString(hash[:6]), PublicKey: base64.StdEncoding.EncodeToString(der)}
	return &localSigner{key: key, public: public}, nil
}

func (signer *localSigner) sign(_ context.Context, message []byte) ([]byte, error) {
	return ed25519.Sign(signer.key, message), nil
}

func (signer *localSigner) publicKey() forwardPublicKey { return signer.public }
