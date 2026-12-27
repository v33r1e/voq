package crypto

import (
	"encoding/hex"
	"errors"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/btcec/v2/schnorr"
)

func PubKeyGen(privKey []byte) ([]byte, error) {
	if len(privKey) != 32 {
		return nil, errors.New("private key must be 32 bytes")
	}
	_, pub := btcec.PrivKeyFromBytes(privKey)
	return schnorr.SerializePubKey(pub), nil
}

func SchnorrSign(msgHash []byte, privKey []byte, auxRand []byte) ([]byte, error) {
	if len(msgHash) != 32 || len(privKey) != 32 {
		return nil, errors.New("msgHash and privKey must be 32 bytes")
	}
	priv, _ := btcec.PrivKeyFromBytes(privKey)
	sig, err := schnorr.Sign(priv, msgHash)
	if err != nil {
		return nil, err
	}
	return sig.Serialize(), nil
}

func SchnorrVerify(msgHash []byte, pubKey []byte, sig []byte) bool {
	if len(msgHash) != 32 || len(pubKey) != 32 || len(sig) != 64 {
		return false
	}
	parsedPub, err := schnorr.ParsePubKey(pubKey)
	if err != nil {
		return false
	}
	parsedSig, err := schnorr.ParseSignature(sig)
	if err != nil {
		return false
	}
	return parsedSig.Verify(msgHash, parsedPub)
}

func SchnorrSignHex(msgHashHex, privKeyHex string) (string, error) {
	mBytes, err := hex.DecodeString(msgHashHex)
	if err != nil {
		return "", err
	}
	pBytes, err := hex.DecodeString(privKeyHex)
	if err != nil {
		return "", err
	}
	sigBytes, err := SchnorrSign(mBytes, pBytes, nil)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sigBytes), nil
}

func SchnorrVerifyHex(msgHashHex, pubKeyHex, sigHex string) bool {
	mBytes, err := hex.DecodeString(msgHashHex)
	if err != nil {
		return false
	}
	pBytes, err := hex.DecodeString(pubKeyHex)
	if err != nil {
		return false
	}
	sBytes, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	return SchnorrVerify(mBytes, pBytes, sBytes)
}
