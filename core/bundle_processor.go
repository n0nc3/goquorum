package core

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/params"
	permission "github.com/ethereum/go-ethereum/permission/core"
)

// SupportedBundleTxFlags is the execution flag mask for the current rules.
// Bit 0 is reserved for AllowFailure. Future flags require activation at a
// configured block height and must remain disabled when replaying earlier blocks.
const SupportedBundleTxFlags uint64 = 0

var (
	ErrInvalidBundle            = errors.New("invalid bundle")
	ErrBundleProcessing         = errors.New("bundle processing error")
	ErrBundleTrace              = errors.New("tracing a bundle transaction is not supported")
	ErrUnsupportedBundleTxFlags = errors.New("unsupported bundle transaction flags")
)

type bundleTransaction struct {
	tx        *types.Transaction
	message   types.Message
	intrinsic uint64
}

type validatedBundle struct {
	sender       common.Address
	transactions []bundleTransaction
}

func validateBundle(config *params.ChainConfig, number *big.Int, tx *types.Transaction, checkPermissions bool) (*validatedBundle, error) {
	if !config.IsBundleTx(number) || !config.IsQuorum || !config.IsEIP155(number) || !config.IsByzantium(number) ||
		config.IsGasPriceEnabled(number) {
		return nil, ErrTxTypeNotSupported
	}
	if size := tx.Size(); size == 0 || size > types.MaxBundleTxSize || uint64(size) > config.GetTransactionSizeLimit(number)*1024 {
		return nil, fmt.Errorf("%w: %w", ErrInvalidBundle, ErrOversizedData)
	}
	items := tx.BundleTransactions()
	if len(items) == 0 || len(items) > types.MaxBundleTransactions {
		return nil, fmt.Errorf("%w: transaction count %d", ErrInvalidBundle, len(items))
	}
	for i, item := range items {
		if unsupported := item.Flags &^ SupportedBundleTxFlags; unsupported != 0 {
			return nil, fmt.Errorf("%w: inner transaction %d: %w: %#x", ErrInvalidBundle, i, ErrUnsupportedBundleTxFlags, unsupported)
		}
	}

	signer := types.MakeSigner(config, number)
	sender, err := types.Sender(signer, tx)
	if err != nil {
		return nil, fmt.Errorf("%w: envelope signature: %w", ErrInvalidBundle, err)
	}
	if checkPermissions {
		// The envelope author uses an account but performs no EVM call.
		if err := permission.CheckAccountPermission(sender, &sender, tx.Value(), nil, tx.Gas(), tx.GasPrice()); err != nil {
			return nil, fmt.Errorf("bundle envelope permission: %w", bundlePermissionError(err))
		}
	}

	next := make(map[common.Address]uint64, len(items)+1)
	checkSequence := func(addr common.Address, nonce uint64) error {
		if nonce == math.MaxUint64 {
			return errors.New("nonce overflow")
		}
		if expected, ok := next[addr]; ok && nonce != expected {
			return fmt.Errorf("nonce %d, want consecutive nonce %d for %s", nonce, expected, addr)
		}
		next[addr] = nonce + 1
		return nil
	}
	if err := checkSequence(sender, tx.Nonce()); err != nil {
		return nil, fmt.Errorf("%w: envelope: %w", ErrInvalidBundle, err)
	}

	rules := config.Rules(number)
	bundle := &validatedBundle{sender: sender, transactions: make([]bundleTransaction, 0, len(items))}
	var gas uint64
	for i, entry := range items {
		inner := entry.Tx
		item, err := validateBundleTransaction(tx, i, inner, signer, rules)
		if err != nil {
			return nil, fmt.Errorf("%w: inner transaction %d: %w", ErrInvalidBundle, i, err)
		}
		if err := checkSequence(item.message.From(), inner.Nonce()); err != nil {
			return nil, fmt.Errorf("%w: inner transaction %d: %w", ErrInvalidBundle, i, err)
		}
		if checkPermissions {
			if err := permission.CheckAccountPermission(item.message.From(), inner.To(), inner.Value(), inner.Data(), inner.Gas(), inner.GasPrice()); err != nil {
				return nil, fmt.Errorf("bundle inner transaction %d permission: %w", i, bundlePermissionError(err))
			}
		}
		// Invariant: gas <= tx.Gas(). Subtraction also rules out overflow.
		if inner.Gas() > tx.Gas()-gas {
			return nil, fmt.Errorf("%w: envelope gas cannot cover inner gas limits", ErrInvalidBundle)
		}
		gas += inner.Gas()
		bundle.transactions = append(bundle.transactions, item)
	}
	return bundle, nil
}

func bundlePermissionError(err error) error {
	if errors.Is(err, permission.ErrNoPermissionForTxn) {
		return fmt.Errorf("%w: %w", ErrInvalidBundle, err)
	}
	return fmt.Errorf("%w: %w", ErrBundleProcessing, err)
}

func validateBundleTransaction(envelope *types.Transaction, index int, tx *types.Transaction, signer types.Signer, rules params.Rules) (bundleTransaction, error) {
	if tx == nil || (tx.Type() != types.LegacyTxType && !(rules.IsBerlin && tx.Type() == types.AccessListTxType)) {
		return bundleTransaction{}, types.ErrTxTypeNotSupported
	}
	if tx.IsPrivate() || tx.IsPrivacyMarker() {
		return bundleTransaction{}, types.ErrTxTypeNotSupported
	}
	if tx.Type() == types.AccessListTxType {
		v, _, _ := tx.RawSignatureValues()
		if v.Sign() < 0 || v.BitLen() > 1 {
			return bundleTransaction{}, types.ErrInvalidSig
		}
	}
	if tx.GasPrice().Sign() != 0 {
		return bundleTransaction{}, ErrInvalidGasPrice
	}
	if tx.Value().Sign() < 0 {
		return bundleTransaction{}, ErrNegativeValue
	}
	sender, err := envelope.BundleTransactionSender(signer, index)
	if err != nil {
		return bundleTransaction{}, err
	}
	msg := types.NewMessage(sender, tx.To(), tx.Nonce(), tx.Value(), tx.Gas(), tx.GasPrice(), tx.Data(), tx.AccessList(), true)
	intrinsic, err := IntrinsicGas(msg.Data(), msg.AccessList(), msg.To() == nil, rules.IsHomestead, rules.IsIstanbul)
	if err != nil {
		return bundleTransaction{}, err
	}
	if msg.Gas() < intrinsic {
		return bundleTransaction{}, ErrIntrinsicGas
	}
	return bundleTransaction{tx: tx, message: msg, intrinsic: intrinsic}, nil
}

// checkNonces simulates the envelope and each inner nonce in order. When
// admitting to the pool, future start nonces are allowed for each sender.
func (b *validatedBundle) checkNonces(tx *types.Transaction, db *state.StateDB, allowFuture bool) (map[common.Address]uint64, error) {
	next := make(map[common.Address]uint64, len(b.transactions)+1)
	check := func(addr common.Address, nonce uint64) error {
		expected, ok := next[addr]
		if !ok {
			expected = db.GetNonce(addr)
			if err := db.Error(); err != nil {
				return fmt.Errorf("%w: %w", ErrBundleProcessing, err)
			}
		}
		switch {
		case nonce < expected:
			return fmt.Errorf("%w: %s has nonce %d, transaction uses %d", ErrNonceTooLow, addr, expected, nonce)
		case nonce > expected && (ok || !allowFuture):
			return fmt.Errorf("%w: %s has nonce %d, transaction uses %d", ErrNonceTooHigh, addr, expected, nonce)
		}
		next[addr] = nonce + 1
		return nil
	}
	if err := check(b.sender, tx.Nonce()); err != nil {
		return nil, err
	}
	for i, item := range b.transactions {
		if err := check(item.message.From(), item.message.Nonce()); err != nil {
			return nil, fmt.Errorf("bundle inner transaction %d: %w", i, err)
		}
	}
	return next, nil
}

// applyBundle executes with the envelope log context on an isolated public
// state. Validation and internal errors leave block gas and consensus state
// unchanged. The caller must Prepare the envelope as for a regular transaction.
func applyBundle(config *params.ChainConfig, bc ChainContext, author *common.Address, gp *GasPool, db *state.StateDB, header *types.Header, tx *types.Transaction, usedGas *uint64, cfg vm.Config) (*types.Receipt, error) {
	bundle, err := validateBundle(config, header.Number, tx, permission.IsV2Permission())
	if err != nil {
		return nil, err
	}
	if tx.Gas() > gp.Gas() {
		return nil, ErrGasLimitReached
	}
	finalNonces, err := bundle.checkNonces(tx, db, false)
	if err != nil {
		return nil, err
	}

	work := db.CopyForBundle()
	work.SetNonce(bundle.sender, tx.Nonce()+1)
	localGas := new(GasPool).AddGas(tx.Gas())
	context := NewEVMBlockContext(header, bc, author)
	hash, blockHash, index := tx.Hash(), db.BlockHash(), db.TxIndex()
	receipt := &types.Receipt{
		Type: tx.Type(), Status: types.ReceiptStatusSuccessful, TxHash: hash,
		BlockHash: blockHash, BlockNumber: header.Number, TransactionIndex: uint(index),
	}
	for i, item := range bundle.transactions {
		work.Prepare(hash, blockHash, index)
		evm := vm.NewEVM(context, NewEVMTxContext(item.message), work, work, config, cfg)
		evm.SetCurrentTX(item.tx)
		result, err := ApplyMessage(evm, item.message, localGas)
		if dbErr := work.Error(); dbErr != nil {
			return nil, fmt.Errorf("%w: inner transaction %d state: %w", ErrBundleProcessing, i, dbErr)
		}
		switch {
		case evm.Cancelled():
			return nil, fmt.Errorf("%w: inner transaction %d execution cancelled", ErrBundleProcessing, i)
		case errors.Is(err, ErrInsufficientFundsForTransfer), errors.Is(err, vm.ErrInsufficientBalance):
			// The ordinary transition has charged intrinsic gas and attempted
			// the upfront transfer. There was no EVM execution to charge.
			receipt.GasUsed += item.intrinsic
			receipt.Status = types.ReceiptStatusFailed
		case errors.Is(err, ErrNonceTooLow), errors.Is(err, ErrNonceTooHigh):
			// The entire nonce sequence was already validated against the
			// initial state. Earlier EVM execution changed this sender's nonce.
			receipt.Status = types.ReceiptStatusFailed
		case err != nil:
			return nil, fmt.Errorf("%w: inner transaction %d: %w", ErrBundleProcessing, i, err)
		default:
			receipt.GasUsed += result.UsedGas
			if result.Failed() {
				receipt.Status = types.ReceiptStatusFailed
			}
		}
		if receipt.Status == types.ReceiptStatusFailed {
			break
		}
		work.Finalise(true)
	}

	if receipt.GasUsed > tx.Gas() || receipt.GasUsed > math.MaxUint64-*usedGas {
		return nil, fmt.Errorf("%w: gas accounting overflow", ErrBundleProcessing)
	}
	if receipt.Status == types.ReceiptStatusFailed {
		snapshot := db.Snapshot()
		for addr, nonce := range finalNonces {
			db.SetNonce(addr, nonce)
		}
		if err := db.Error(); err != nil {
			db.RevertToSnapshot(snapshot)
			return nil, fmt.Errorf("%w: %w", ErrBundleProcessing, err)
		}
		db.Finalise(true)
	} else {
		// In this EVM a signer can have code. If a successful SELFDESTRUCT
		// deleted such a sender, retain its consumed nonces without restoring
		// the deleted code, storage or balance. Keep any higher EVM nonce.
		for addr, nonce := range finalNonces {
			if work.GetNonce(addr) < nonce {
				work.SetNonce(addr, nonce)
			}
		}
		if err := work.Error(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrBundleProcessing, err)
		}
		work.Finalise(true)
		db.AcceptBundle(work)
		receipt.Logs = db.GetLogs(hash)
		for _, event := range receipt.Logs {
			event.BlockNumber = header.Number.Uint64()
		}
		receipt.Bloom = types.CreateBloom(types.Receipts{receipt})
	}
	// The entire envelope gas limit was available. Charge only actual usage.
	*gp -= GasPool(receipt.GasUsed)
	*usedGas += receipt.GasUsed
	receipt.CumulativeGasUsed = *usedGas
	return receipt, nil
}
