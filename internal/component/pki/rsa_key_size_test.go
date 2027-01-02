package pki

import (
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ze-software/ze/internal/component/config"
	"github.com/ze-software/ze/internal/core/opererr"
)

func syntheticRSAPublicKey(bits int) *rsa.PublicKey {
	n := new(big.Int)
	n.SetBit(n, bits-1, 1)
	n.SetBit(n, 0, 1)
	return &rsa.PublicKey{N: n, E: 65537}
}

func syntheticRSACertB64(t *testing.T, bits int, isCA bool) string {
	t.Helper()
	caKey, caDER := testCACertDER(t)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(100),
		Subject:               pkix.Name{CommonName: "Synthetic RSA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	if isCA {
		tmpl.KeyUsage = x509.KeyUsageCertSign
	} else {
		tmpl.KeyUsage = x509.KeyUsageDigitalSignature
	}

	der, err := x509.CreateCertificate(nil, tmpl, caCert, syntheticRSAPublicKey(bits), caKey)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(der)
}

func syntheticRSAPrivateKeyB64(t *testing.T, bits int) string {
	t.Helper()
	half := bits / 2
	p := new(big.Int)
	p.SetBit(p, half, 1)
	p.SetBit(p, 0, 1)
	q := new(big.Int)
	q.SetBit(q, bits-1-half, 1)
	q.SetBit(q, bits-2-half, 1)
	q.SetBit(q, 0, 1)
	q.SetBit(q, 1, 1)

	e := big.NewInt(65537)
	pMinus1 := new(big.Int).Sub(p, big.NewInt(1))
	qMinus1 := new(big.Int).Sub(q, big.NewInt(1))
	phi := new(big.Int).Mul(pMinus1, qMinus1)
	d := new(big.Int).ModInverse(e, phi)
	qInv := new(big.Int).ModInverse(q, p)
	for d == nil || qInv == nil {
		q.Add(q, big.NewInt(2))
		qMinus1.Sub(q, big.NewInt(1))
		phi.Mul(pMinus1, qMinus1)
		d = new(big.Int).ModInverse(e, phi)
		qInv = new(big.Int).ModInverse(q, p)
	}

	key := &rsa.PrivateKey{
		D:      d,
		Primes: []*big.Int{p, q},
		Precomputed: rsa.PrecomputedValues{
			Dp:   new(big.Int).Mod(d, pMinus1),
			Dq:   new(big.Int).Mod(d, qMinus1),
			Qinv: qInv,
		},
	}
	key.N = new(big.Int).Mul(p, q)
	key.E = 65537
	require.NoError(t, key.Validate())
	der := x509.MarshalPKCS1PrivateKey(key)
	return base64.StdEncoding.EncodeToString(der)
}

func TestParseConfigAccepts8192BitRSAKeys(t *testing.T) {
	caB64 := syntheticRSACertB64(t, 8192, true)
	certB64 := syntheticRSACertB64(t, 8192, false)

	cfg, err := ParseConfig(makePKITree(t, caB64, certB64, ""))
	require.NoError(t, err)
	assert.Contains(t, cfg.CACerts, "test-ca")
	assert.Contains(t, cfg.Certificates, "dev-1")

	ecKey, ecCADER := testCACertDER(t)
	devKey, ecDevDER := testDeviceCertDER(t, ecKey, ecCADER)
	ecCfg, err := ParseConfig(makePKITree(t,
		base64.StdEncoding.EncodeToString(ecCADER),
		base64.StdEncoding.EncodeToString(ecDevDER),
		marshalKeyB64(t, devKey),
	))
	require.NoError(t, err)
	assert.Contains(t, ecCfg.CACerts, "test-ca")
	assert.Contains(t, ecCfg.Certificates, "dev-1")
}

func TestParseConfigRefusesOversizedRSAKeys(t *testing.T) {
	caKey, caDER := testCACertDER(t)
	_, devDER := testDeviceCertDER(t, caKey, caDER)
	validDevB64 := base64.StdEncoding.EncodeToString(devDER)
	oversizedCAB64 := syntheticRSACertB64(t, 8193, true)
	oversizedDevB64 := syntheticRSACertB64(t, 8193, false)
	oversizedKeyB64 := syntheticRSAPrivateKeyB64(t, 8193)

	t.Run("ca_certificate", func(t *testing.T) {
		_, err := ParseConfig(makePKITree(t, oversizedCAB64, "", ""))
		require.Error(t, err)
		var oe *opererr.Error
		require.True(t, errors.As(err, &oe), "expected opererr.Error, got: %v", err)
		assert.Contains(t, oe.Problem(), "8193 bits")
		assert.Contains(t, oe.Fix(), "set pki ca test-ca certificate ")
	})

	t.Run("device_certificate", func(t *testing.T) {
		_, err := ParseConfig(makePKITree(t, "", oversizedDevB64, ""))
		require.Error(t, err)
		var oe *opererr.Error
		require.True(t, errors.As(err, &oe), "expected opererr.Error, got: %v", err)
		assert.Contains(t, oe.Problem(), "8193 bits")
		assert.Contains(t, oe.Fix(), "set pki certificate dev-1 certificate ")
	})

	t.Run("intermediate_certificate", func(t *testing.T) {
		tree := makePKITree(t, "", validDevB64, "")
		pkiRoot := tree.GetContainer("pki")
		certEntry := pkiRoot.GetList("certificate")["dev-1"]
		certEntry.AppendSlice("intermediate", []string{oversizedCAB64})

		_, err := ParseConfig(tree)
		require.Error(t, err)
		var oe *opererr.Error
		require.True(t, errors.As(err, &oe), "expected opererr.Error, got: %v", err)
		assert.Contains(t, oe.Problem(), "8193 bits")
		assert.Contains(t, oe.Fix(), "set pki certificate dev-1 intermediate ")
	})

	t.Run("private_key", func(t *testing.T) {
		tree := config.NewTree()
		pkiRoot := tree.GetOrCreateContainer("pki")
		certEntry := config.NewTree()
		certEntry.Set("certificate", validDevB64)
		certEntry.Set("private-key", oversizedKeyB64)
		pkiRoot.AddListEntry("certificate", "dev-1", certEntry)

		_, err := ParseConfig(tree)
		require.Error(t, err)
		var oe *opererr.Error
		require.True(t, errors.As(err, &oe), "expected opererr.Error, got: %v", err)
		assert.Contains(t, oe.Problem(), "8193 bits")
		assert.Contains(t, oe.Fix(), "set pki certificate dev-1 private-key ")
	})

	t.Run("ca_certificate_pem", func(t *testing.T) {
		caDER, err := base64.StdEncoding.DecodeString(oversizedCAB64)
		require.NoError(t, err)
		caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))

		_, err = ParseConfig(makePKITree(t, caPEM, "", ""))
		require.Error(t, err)
		var oe *opererr.Error
		require.True(t, errors.As(err, &oe), "expected opererr.Error, got: %v", err)
		assert.Contains(t, oe.Problem(), "8193 bits")
		assert.Contains(t, oe.Fix(), "set pki ca test-ca certificate ")
	})

	t.Run("private_key_pkcs8", func(t *testing.T) {
		pkcs1DER, err := base64.StdEncoding.DecodeString(oversizedKeyB64)
		require.NoError(t, err)
		privKey, err := x509.ParsePKCS1PrivateKey(pkcs1DER)
		require.NoError(t, err)
		pkcs8DER, err := x509.MarshalPKCS8PrivateKey(privKey)
		require.NoError(t, err)
		pkcs8PEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8DER}))

		for _, encoded := range []string{
			base64.StdEncoding.EncodeToString(pkcs8DER),
			pkcs8PEM,
		} {
			tree := config.NewTree()
			pkiRoot := tree.GetOrCreateContainer("pki")
			certEntry := config.NewTree()
			certEntry.Set("certificate", validDevB64)
			certEntry.Set("private-key", encoded)
			pkiRoot.AddListEntry("certificate", "dev-1", certEntry)

			_, err := ParseConfig(tree)
			require.Error(t, err)
			var oe *opererr.Error
			require.True(t, errors.As(err, &oe), "expected opererr.Error, got: %v", err)
			assert.Contains(t, oe.Problem(), "8193 bits")
			assert.Contains(t, oe.Fix(), "set pki certificate dev-1 private-key ")
		}
	})
}

func TestParseJSONRSAKeySizeLimit(t *testing.T) {
	acceptedCAB64 := syntheticRSACertB64(t, 8192, true)
	acceptedJSON := `{"pki":{"ca":{"edge-ca":{"certificate":"` + acceptedCAB64 + `"}}}}`
	cfg, err := ParseJSON(acceptedJSON)
	require.NoError(t, err)
	assert.Contains(t, cfg.CACerts, "edge-ca")

	refusedCAB64 := syntheticRSACertB64(t, 8193, true)
	refusedJSON := `{"pki":{"ca":{"edge-ca":{"certificate":"` + refusedCAB64 + `"}}}}`
	_, err = ParseJSON(refusedJSON)
	require.Error(t, err)
	var oe *opererr.Error
	require.True(t, errors.As(err, &oe), "expected opererr.Error, got: %v", err)
	assert.Contains(t, oe.Problem(), "8193 bits")
	assert.Contains(t, oe.Fix(), "set pki ca edge-ca certificate ")
}
