package fake

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	protocommon "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	protodsse "github.com/sigstore/protobuf-specs/gen/pb-go/dsse"
	protorekor "github.com/sigstore/protobuf-specs/gen/pb-go/rekor/v1"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"google.golang.org/protobuf/encoding/protojson"
)

// Sigstore signs with keys that only the tests trust.
var Sigstore = sync.OnceValue(func() *ca.VirtualSigstore {
	sigstore, err := ca.NewVirtualSigstore()
	if err != nil {
		panic(err)
	}
	return sigstore
})

// Verifier trusts these signatures. Their certificates are in no log.
func Verifier(context.Context) (*verify.Verifier, error) {
	return verify.NewVerifier(Sigstore(), verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
}

// Signed is the statement of cosign that somebody vouches for an image.
const Signed = "https://sigstore.dev/cosign/sign/v1"

// Signature returns what a registry keeps for an image that somebody has signed, who has an
// address such as "release@example.com".
func Signature(signer, digest, statement string) ([]byte, error) {
	body, err := json.Marshal(map[string]any{
		"_type":         "https://in-toto.io/Statement/v1",
		"subject":       []any{map[string]any{"digest": map[string]string{"sha256": strings.TrimPrefix(digest, "sha256:")}}},
		"predicateType": statement,
		"predicate":     map[string]any{},
	})
	if err != nil {
		return nil, err
	}
	entity, err := Sigstore().AttestAtTime(signer, "https://accounts.example.com", body, time.Now().Add(5*time.Minute), true)
	if err != nil {
		return nil, err
	}
	content, _ := entity.VerificationContent()
	signed, _ := entity.SignatureContent()
	times, _ := entity.Timestamps()
	entries, _ := entity.TlogEntries()
	envelope, ok := signed.(*bundle.Envelope)
	if !ok {
		return nil, fmt.Errorf("the signature is a %T", signed)
	}
	sum, err := base64.StdEncoding.DecodeString(envelope.Signatures[0].Sig)
	if err != nil {
		return nil, err
	}
	entry := entries[0].TransparencyLogEntry()
	entry.KindVersion = &protorekor.KindVersion{Kind: "dsse", Version: "0.0.1"}
	return protojson.Marshal(&protobundle.Bundle{
		MediaType: "application/vnd.dev.sigstore.bundle.v0.3+json",
		VerificationMaterial: &protobundle.VerificationMaterial{
			Content:                   &protobundle.VerificationMaterial_Certificate{Certificate: &protocommon.X509Certificate{RawBytes: content.Certificate().Raw}},
			TlogEntries:               []*protorekor.TransparencyLogEntry{entry},
			TimestampVerificationData: &protobundle.TimestampVerificationData{Rfc3161Timestamps: []*protocommon.RFC3161SignedTimestamp{{SignedTimestamp: times[0]}}},
		},
		Content: &protobundle.Bundle_DsseEnvelope{DsseEnvelope: &protodsse.Envelope{
			Payload: body, PayloadType: envelope.PayloadType, Signatures: []*protodsse.Signature{{Sig: sum}},
		}},
	})
}
