package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"
)

func TestBundleTransactionEncoding(t *testing.T) {
	id := big.NewInt(10)
	signer := LatestSignerForChainID(id)
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	otherKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	to := common.Address{19: 1}
	storage := common.Hash{31: 2}
	input := &AccessListTx{
		ChainID: id, Nonce: 2, Gas: 100000, To: &to, Data: []byte{1, 2},
		AccessList: AccessList{{Address: to, StorageKeys: []common.Hash{storage}}},
	}
	legacy := MustSignNewTx(key, signer, &LegacyTx{Gas: 21000, To: &to})
	typed := MustSignNewTx(otherKey, signer, input)
	unsigned := &BundleTx{ChainID: id, Nonce: 3, Gas: 121000, Transactions: []BundleTxItem{{Tx: legacy}, {Tx: typed}}}
	bundle := MustSignNewTx(key, signer, unsigned)

	wire, err := bundle.MarshalBinary()
	require.NoError(t, err)
	blockRLP, err := rlp.EncodeToBytes(bundle)
	require.NoError(t, err)
	payload, err := json.Marshal(bundle)
	require.NoError(t, err)
	require.Equal(t, byte(BundleTxType), wire[0])
	require.Equal(t, crypto.Keccak256Hash(wire), bundle.Hash())
	require.EqualValues(t, len(wire), bundle.Size())
	v, r, s := bundle.RawSignatureValues()
	unsignedFields := []interface{}{
		id, uint64(3), uint64(121000),
		[][]interface{}{{uint64(0), legacy}, {uint64(0), typed}},
	}
	expected, err := rlp.EncodeToBytes(append(unsignedFields, v, r, s))
	require.NoError(t, err)
	require.Equal(t, expected, wire[1:])
	signingPayload, err := rlp.EncodeToBytes(unsignedFields)
	require.NoError(t, err)
	require.Equal(t, crypto.Keccak256Hash([]byte{BundleTxType}, signingPayload), signer.Hash(bundle))

	for _, tc := range []struct {
		name   string
		decode func(*Transaction) error
	}{
		{"binary", func(tx *Transaction) error { return tx.UnmarshalBinary(wire) }},
		{"rlp", func(tx *Transaction) error { return rlp.DecodeBytes(blockRLP, tx) }},
		{"json", func(tx *Transaction) error { return json.Unmarshal(payload, tx) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Reuse a transaction with populated caches.
			tx := NewTx(&LegacyTx{Gas: 1})
			tx.Hash()
			tx.Size()
			require.NoError(t, tc.decode(tx))
			require.Equal(t, bundle.Hash(), tx.Hash())
			require.Equal(t, bundle.Size(), tx.Size())
			from, err := Sender(signer, tx)
			require.NoError(t, err)
			require.Equal(t, crypto.PubkeyToAddress(key.PublicKey), from)
			for i, item := range tx.BundleTransactions() {
				require.Zero(t, item.Flags)
				actual, err := item.Tx.MarshalBinary()
				require.NoError(t, err)
				original, err := unsigned.Transactions[i].Tx.MarshalBinary()
				require.NoError(t, err)
				require.Equal(t, original, actual)
			}
			from, err = Sender(signer, tx.BundleTransactions()[1].Tx)
			require.NoError(t, err)
			require.Equal(t, crypto.PubkeyToAddress(otherKey.PublicKey), from)
		})
	}

	// Neither the constructor arguments nor the accessor expose mutable
	// consensus fields inside the signed envelope.
	typed.Data()[0] = 9
	typed.AccessList()[0].StorageKeys[0][31] = 9
	for _, item := range bundle.BundleTransactions() {
		inner := item.Tx
		inner.ChainId().SetUint64(99)
		if len(inner.Data()) > 0 {
			inner.Data()[0] = 10
			inner.AccessList()[0].StorageKeys[0][31] = 10
		}
		v, r, s := inner.RawSignatureValues()
		v.SetUint64(99)
		r.SetUint64(99)
		s.SetUint64(99)
	}
	unsigned.Transactions[0] = BundleTxItem{Flags: 1}
	bundle.ChainId().SetUint64(99)
	v, _, _ = bundle.RawSignatureValues()
	v.SetUint64(99)
	after, err := bundle.MarshalBinary()
	require.NoError(t, err)
	require.Equal(t, wire, after)
	require.Equal(t, crypto.Keccak256Hash(after), bundle.Hash())

	// A recoverable signature over a different payload no longer
	// authenticates the original envelope sender.
	originalSender := crypto.PubkeyToAddress(key.PublicKey)
	for _, change := range []func([]BundleTxItem) []BundleTxItem{
		func(items []BundleTxItem) []BundleTxItem { return []BundleTxItem{items[1], items[0]} },
		func(items []BundleTxItem) []BundleTxItem { return items[:1] },
		func(items []BundleTxItem) []BundleTxItem { return append(items, items[0]) },
		func(items []BundleTxItem) []BundleTxItem { items[1].Tx.Data()[0]++; return items },
		func(items []BundleTxItem) []BundleTxItem { items[1].Flags = BundleTxFlagAllowFailure; return items },
	} {
		altered := bundle.inner.copy().(*BundleTx)
		altered.Transactions = change(altered.Transactions)
		tx := NewTx(altered)
		require.NotEqual(t, signer.Hash(bundle), signer.Hash(tx))
		require.NotEqual(t, bundle.Hash(), tx.Hash())
		from, err := Sender(signer, tx)
		if err == nil {
			require.NotEqual(t, originalSender, from)
		}
	}

	invalid := bundle.inner.copy().(*BundleTx)
	invalid.V.SetUint64(10)
	_, err = Sender(signer, NewTx(invalid))
	require.ErrorIs(t, err, ErrInvalidSig)
	_, err = Sender(LatestSignerForChainID(big.NewInt(11)), bundle)
	require.ErrorIs(t, err, ErrInvalidChainId)
}

func TestBundleRejectsInvalidWirePayload(t *testing.T) {
	regular := NewTx(&LegacyTx{Data: []byte{42}})
	oversized := NewTx(&LegacyTx{Data: bytes.Repeat([]byte{1}, MaxBundleTxSize)})
	nested := NewTx(&BundleTx{Transactions: []BundleTxItem{{Tx: regular}}})
	tooMany := make([]BundleTxItem, MaxBundleTransactions+1)
	for i := range tooMany {
		tooMany[i].Tx = regular
	}
	for name, items := range map[string][]BundleTxItem{
		"empty": nil, "nil": {{}}, "nested": {{Tx: nested}}, "oversized": {{Tx: oversized}}, "count": tooMany,
	} {
		t.Run(name, func(t *testing.T) {
			bundle := NewTx(&BundleTx{Transactions: items})
			wire, err := bundle.MarshalBinary()
			require.NoError(t, err)
			require.Error(t, new(Transaction).UnmarshalBinary(wire))
			payload, err := json.Marshal(bundle)
			require.NoError(t, err)
			require.Error(t, json.Unmarshal(payload, new(Transaction)))
		})
	}

	// Unknown typed transaction embedded as an RLP string.
	payload, err := rlp.EncodeToBytes([]interface{}{
		big.NewInt(10), uint64(0), uint64(21000), [][]interface{}{{uint64(0), []byte{0x79, 0xc0}}},
		uint(0), uint(0), uint(0),
	})
	require.NoError(t, err)
	require.Error(t, new(Transaction).UnmarshalBinary(append([]byte{BundleTxType}, payload...)))
	// The earlier wire format lacked the item wrapper.
	previousPayload, err := rlp.EncodeToBytes([]interface{}{
		big.NewInt(10), uint64(0), uint64(21000), []*Transaction{regular},
		uint(0), uint(0), uint(0),
	})
	require.NoError(t, err)
	require.Error(t, new(Transaction).UnmarshalBinary(append([]byte{BundleTxType}, previousPayload...)))
	for _, item := range []string{
		`{"flags":"0x0","transaction":{"type":"0x79"}}`,
		`{"transaction":{"type":"0x0","nonce":"0x0","gas":"0x5208","gasPrice":"0x0","value":"0x0","input":"0x","v":"0x0","r":"0x0","s":"0x0"}}`,
	} {
		payload := fmt.Sprintf(`{"type":"0x%x","chainId":"0xa","nonce":"0x0","gas":"0x5208","v":"0x0","r":"0x0","s":"0x0","transactions":[%s]}`, BundleTxType, item)
		require.Error(t, json.Unmarshal([]byte(payload), new(Transaction)))
	}
}

func TestBundleItemPreservesFlagsAndSignedTransaction(t *testing.T) {
	const flags = uint64(1<<63 | 1)
	signer := LatestSignerForChainID(big.NewInt(10))
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	to := common.Address{19: 1}
	inner := MustSignNewTx(key, signer, &LegacyTx{Gas: 21000, To: &to})
	unsigned := &BundleTx{Gas: inner.Gas(), Transactions: []BundleTxItem{{Flags: flags, Tx: inner}}}
	bundle := MustSignNewTx(key, signer, unsigned)
	unsigned.Transactions[0].Flags = 0
	items := bundle.BundleTransactions()
	require.Equal(t, flags, items[0].Flags)
	items[0].Flags = 0

	raw, err := bundle.MarshalBinary()
	require.NoError(t, err)
	binary := new(Transaction)
	require.NoError(t, binary.UnmarshalBinary(raw))
	raw, err = rlp.EncodeToBytes(bundle)
	require.NoError(t, err)
	blockRLP := new(Transaction)
	require.NoError(t, rlp.DecodeBytes(raw, blockRLP))
	raw, err = json.Marshal(bundle)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"flags":"0x8000000000000001"`)
	decodedJSON := new(Transaction)
	require.NoError(t, json.Unmarshal(raw, decodedJSON))

	for _, envelope := range []*Transaction{bundle, binary, blockRLP, decodedJSON} {
		require.Equal(t, bundle.Hash(), envelope.Hash())
		item := envelope.BundleTransactions()[0]
		require.Equal(t, flags, item.Flags)
		require.Equal(t, inner.Hash(), item.Tx.Hash())
		require.Equal(t, signer.Hash(inner), signer.Hash(item.Tx))
		v, r, s := inner.RawSignatureValues()
		itemV, itemR, itemS := item.Tx.RawSignatureValues()
		require.Equal(t, v, itemV)
		require.Equal(t, r, itemR)
		require.Equal(t, s, itemS)
	}
}
