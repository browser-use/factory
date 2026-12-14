package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"
)

type testKMS struct {
	public *kms.GetPublicKeyOutput
	get    *kms.GetPublicKeyInput
	input  *kms.SignInput
}

func (client *testKMS) GetPublicKey(_ context.Context, input *kms.GetPublicKeyInput, _ ...func(*kms.Options)) (*kms.GetPublicKeyOutput, error) {
	client.get = input
	return client.public, nil
}

func (client *testKMS) Sign(_ context.Context, input *kms.SignInput, _ ...func(*kms.Options)) (*kms.SignOutput, error) {
	client.input = input
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	return &kms.SignOutput{Signature: ed25519.Sign(key, input.Message)}, nil
}

func TestForwardSigningVector(testContext *testing.T) {
	const (
		path      = "/factory/a/b?name=%27&plus=%2B&space=a+b&x=first&x=second"
		pin       = "MCowBQYDK2VwAyEAiojj3XQJ8ZX9UtstPLpdcspnCb8dlBIb83SIAbQPb1w="
		signature = "Idm9aqpgjJb-u1yvHZUlfxob7RjU3LLEdJoDmznW-2ivsvJtpF21qZgaHHkyVkT9dZJK3xTJ99FdxBknIHyZAw"
		keyID     = "12345678-1234-1234-1234-123456abcdef"
		keyAlias  = "alias/factory-gate"
	)
	encodedPath, err := json.Marshal(path)
	if err != nil {
		testContext.Fatal(err)
	}
	claims := `{"email":"member@example.com","sid":"abababababababababababababababab","admin":true,"test":false,"method":"GET","path":` + string(encodedPath) + `,"body":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","iat":1800000000,"nonce":"AAAAAAAAAAAAAAAAAAAAAA","env":"production"}`
	der, err := base64.StdEncoding.DecodeString(pin)
	if err != nil {
		testContext.Fatal(err)
	}
	client := &testKMS{public: &kms.GetPublicKeyOutput{
		KeyId: aws.String(keyID), KeySpec: types.KeySpecEccNistEdwards25519, KeyUsage: types.KeyUsageTypeSignVerify,
		SigningAlgorithms: []types.SigningAlgorithmSpec{types.SigningAlgorithmSpecEd25519Sha512}, PublicKey: der,
	}}
	remote, err := newKMSSigner(testContext.Context(), client, keyAlias)
	if err != nil {
		testContext.Fatal(err)
	}
	if aws.ToString(client.get.KeyId) != keyAlias || remote.publicKey() != (forwardPublicKey{ID: "123456abcdef", PublicKey: pin}) {
		testContext.Fatalf("unexpected KMS key lookup or publication: %v, %+v", client.get, remote.publicKey())
	}
	local := &localSigner{key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))}
	message := []byte("v1." + base64.RawURLEncoding.EncodeToString([]byte(claims)))
	for _, signer := range []forwardSigner{remote, local} {
		signed, err := signer.sign(testContext.Context(), message)
		if err != nil || base64.RawURLEncoding.EncodeToString(signed) != signature {
			testContext.Fatalf("%T signature = %x (%v)", signer, signed, err)
		}
	}
	if aws.ToString(client.input.KeyId) != keyID || client.input.MessageType != types.MessageTypeRaw ||
		client.input.SigningAlgorithm != types.SigningAlgorithmSpecEd25519Sha512 || !bytes.Equal(client.input.Message, message) {
		testContext.Fatalf("unexpected KMS Sign input: %+v", client.input)
	}
	client.public.KeySpec = types.KeySpecEccNistP256
	if _, err := newKMSSigner(testContext.Context(), client, keyAlias); err == nil {
		testContext.Fatal("accepted a P-256 KMS key")
	}
}
