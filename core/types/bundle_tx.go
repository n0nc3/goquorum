package types

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

const (
	BundleTxType = 0x7e

	// BundleTxFlagAllowFailure reserves bit 0 for future consensus rules.
	BundleTxFlagAllowFailure uint64 = 1 << 0

	MaxBundleTransactions = 32
	// MaxBundleTxSize is the absolute wire limit. The chain's transaction size
	// limit may impose a lower limit at the inclusion block.
	MaxBundleTxSize = 128 * 1024
)

var ErrInvalidBundlePayload = errors.New("invalid bundle transaction payload")

// BundleTxItem wraps a signed transaction with flags that apply inside the bundle.
type BundleTxItem struct {
	Flags uint64
	Tx    *Transaction
}

// BundleTx is a typed envelope for an ordered sequence of signed public transactions.
type BundleTx struct {
	ChainID      *big.Int
	Nonce        uint64
	Gas          uint64
	Transactions []BundleTxItem
	V, R, S      *big.Int
}

func (tx *BundleTx) copy() TxData {
	copyInt := func(n *big.Int) *big.Int {
		if n == nil {
			return new(big.Int)
		}
		return new(big.Int).Set(n)
	}
	return &BundleTx{
		ChainID: copyInt(tx.ChainID), Nonce: tx.Nonce, Gas: tx.Gas,
		Transactions: copyBundleTransactions(tx.Transactions),
		V:            copyInt(tx.V), R: copyInt(tx.R), S: copyInt(tx.S),
	}
}

func copyBundleTransactions(items []BundleTxItem) []BundleTxItem {
	copies := make([]BundleTxItem, len(items))
	for i, item := range items {
		copies[i].Flags = item.Flags
		if item.Tx != nil {
			copies[i].Tx = NewTx(item.Tx.inner)
		}
	}
	return copies
}

// BundleTransactions returns independent copies of the enclosed items and transactions.
func (tx *Transaction) BundleTransactions() []BundleTxItem {
	if bundle, ok := tx.inner.(*BundleTx); ok {
		return copyBundleTransactions(bundle.Transactions)
	}
	return nil
}

// BundleTransactionSender recovers the signer of the enclosed transaction at
// index. Recovery is cached on the immutable payload owned by the envelope.
func (tx *Transaction) BundleTransactionSender(signer Signer, index int) (common.Address, error) {
	bundle, ok := tx.inner.(*BundleTx)
	if !ok || index < 0 || index >= len(bundle.Transactions) || bundle.Transactions[index].Tx == nil {
		return common.Address{}, ErrInvalidBundlePayload
	}
	return Sender(signer, bundle.Transactions[index].Tx)
}

// decodeBundleTx decodes each inner transaction from its canonical block RLP
// representation. Check the type before decoding to prohibit recursive bundles.
func decodeBundleTx(payload []byte) (*BundleTx, error) {
	if len(payload) >= MaxBundleTxSize {
		return nil, fmt.Errorf("%w: envelope exceeds %d bytes", ErrInvalidBundlePayload, MaxBundleTxSize)
	}
	var wire struct {
		ChainID *big.Int
		Nonce   uint64
		Gas     uint64
		Items   []struct {
			Flags uint64
			Tx    rlp.RawValue
		}
		V, R, S *big.Int
	}
	if err := rlp.DecodeBytes(payload, &wire); err != nil {
		return nil, err
	}
	if len(wire.Items) == 0 || len(wire.Items) > MaxBundleTransactions {
		return nil, fmt.Errorf("%w: transaction count %d", ErrInvalidBundlePayload, len(wire.Items))
	}
	items := make([]BundleTxItem, len(wire.Items))
	for i, item := range wire.Items {
		kind, data, _, err := rlp.Split(item.Tx)
		if err != nil {
			return nil, err
		}
		if kind != rlp.List && (len(data) == 0 || data[0] != AccessListTxType) {
			return nil, fmt.Errorf("%w: unsupported inner type at index %d", ErrInvalidBundlePayload, i)
		}
		tx := new(Transaction)
		if err := rlp.DecodeBytes(item.Tx, tx); err != nil {
			return nil, fmt.Errorf("bundle transaction %d: %w", i, err)
		}
		items[i] = BundleTxItem{Flags: item.Flags, Tx: tx}
	}
	return &BundleTx{wire.ChainID, wire.Nonce, wire.Gas, items, wire.V, wire.R, wire.S}, nil
}

func (tx *BundleTx) txType() byte           { return BundleTxType }
func (tx *BundleTx) chainID() *big.Int      { return new(big.Int).Set(tx.ChainID) }
func (tx *BundleTx) accessList() AccessList { return nil }
func (tx *BundleTx) data() []byte           { return nil }
func (tx *BundleTx) gas() uint64            { return tx.Gas }
func (tx *BundleTx) gasPrice() *big.Int     { return new(big.Int) }
func (tx *BundleTx) value() *big.Int        { return new(big.Int) }
func (tx *BundleTx) nonce() uint64          { return tx.Nonce }
func (tx *BundleTx) to() *common.Address    { return nil }

func (tx *BundleTx) rawSignatureValues() (v, r, s *big.Int) {
	return new(big.Int).Set(tx.V), new(big.Int).Set(tx.R), new(big.Int).Set(tx.S)
}

func (tx *BundleTx) setSignatureValues(chainID, v, r, s *big.Int) {
	tx.ChainID.Set(chainID)
	tx.V.Set(v)
	tx.R.Set(r)
	tx.S.Set(s)
}
