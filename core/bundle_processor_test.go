package core

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/consensus/ethash"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"
)

func bundleTestConfig() *params.ChainConfig {
	config := *params.AllEthashProtocolChanges
	config.IsQuorum = true
	config.EnableGasPriceBlock = nil
	config.BundleTxBlock = big.NewInt(1)
	config.BerlinBlock = big.NewInt(0)
	return &config
}

func bundleTestKey(t testing.TB) *ecdsa.PrivateKey {
	t.Helper()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	return key
}

func bundleTestEnvelope(signer types.Signer, key *ecdsa.PrivateKey, nonce, gas uint64, txs ...*types.Transaction) *types.Transaction {
	items := make([]types.BundleTxItem, len(txs))
	for i, tx := range txs {
		items[i] = types.BundleTxItem{Tx: tx}
	}
	return types.MustSignNewTx(key, signer, &types.BundleTx{
		ChainID: signer.ChainID(), Nonce: nonce, Gas: gas, Transactions: items,
	})
}

func bundleTestState(t testing.TB) *state.StateDB {
	t.Helper()
	db, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	require.NoError(t, err)
	return db
}

func bundleTestApply(config *params.ChainConfig, db *state.StateDB, header *types.Header, gp *GasPool, used *uint64, tx *types.Transaction) (*types.Receipt, error) {
	db.Prepare(tx.Hash(), common.Hash{}, 0)
	receipt, _, err := ApplyTransaction(config, nil, &header.Coinbase, gp, db, nil, header, tx, used, vm.Config{}, false, nil, false)
	return receipt, err
}

func TestBundleBlockImport(t *testing.T) {
	config := bundleTestConfig()
	signer := types.LatestSigner(config)
	a, b, c, d, e := bundleTestKey(t), bundleTestKey(t), bundleTestKey(t), bundleTestKey(t), bundleTestKey(t)
	addr := func(key *ecdsa.PrivateKey) common.Address { return crypto.PubkeyToAddress(key.PublicKey) }
	recorder, reverter, coinbase := common.Address{19: 0xa0}, common.Address{19: 0xa1}, common.Address{19: 0xa2}
	// Store CALLER, ORIGIN, NUMBER and the input word, then log the word.
	recordCode := common.FromHex("0x33600055326001554360025560003580600355600052602a60206000a100")
	genesis := &Genesis{
		Config: config, GasLimit: 3_000_000, Difficulty: big.NewInt(1),
		Alloc: GenesisAlloc{
			addr(a):  {Nonce: 10, Balance: big.NewInt(0)},
			addr(b):  {Nonce: 20, Balance: big.NewInt(30)},
			addr(c):  {Nonce: 30, Balance: big.NewInt(0)},
			addr(d):  {Nonce: 40, Balance: big.NewInt(0)},
			addr(e):  {Balance: big.NewInt(0)},
			recorder: {Balance: big.NewInt(0), Code: recordCode},
			reverter: {Balance: big.NewInt(0), Code: common.FromHex("0x60006000fd")},
		},
	}
	call := func(key *ecdsa.PrivateKey, nonce uint64, to common.Address, value int64, tag byte) *types.Transaction {
		data := common.Hash{31: tag}
		return types.MustSignNewTx(key, signer, &types.AccessListTx{
			Nonce: nonce, Gas: 160000, To: &to, Value: big.NewInt(value), Data: data[:],
			AccessList: types.AccessList{{Address: to, StorageKeys: []common.Hash{{}, {31: 1}, {31: 2}, {31: 3}}}},
		})
	}
	create := func(key *ecdsa.PrivateKey, nonce uint64) *types.Transaction {
		// Deploy one byte of runtime code.
		return types.MustSignNewTx(key, signer, &types.LegacyTx{Nonce: nonce, Gas: 160000, Data: common.FromHex("0x600160005360016000f3")})
	}
	before := call(e, 0, recorder, 0, 1)
	fundingAddress := addr(c)
	funding := types.MustSignNewTx(b, signer, &types.LegacyTx{Nonce: 20, Gas: params.TxGas, To: &fundingAddress, Value: big.NewInt(7)})
	creation := create(b, 21)
	success := bundleTestEnvelope(signer, a, 10, 640000, funding, call(c, 30, recorder, 4, 2), creation, call(d, 40, recorder, 0, 3))
	rolledBackCall := call(b, 22, recorder, 1, 4)
	rolledBackCreation := create(b, 23)
	revert := call(c, 31, reverter, 1, 0)
	unexecuted := call(b, 24, recorder, 1, 5)
	failure := bundleTestEnvelope(signer, a, 11, 800000, rolledBackCall, rolledBackCreation, revert, unexecuted, call(d, 41, recorder, 0, 6))
	// The signer of this envelope also sends its inner transaction.
	self := bundleTestEnvelope(signer, a, 12, 160000, call(a, 13, recorder, 0, 7))
	again := bundleTestEnvelope(signer, d, 42, 160000, call(c, 32, reverter, 0, 8))
	after := call(b, 25, recorder, 2, 9)
	txs := []*types.Transaction{before, success, failure, self, again, after}

	writerDB := rawdb.NewMemoryDatabase()
	parent := genesis.MustCommit(writerDB)
	engine := ethash.NewFaker()
	blocks, originalReceipts := GenerateChain(config, parent, engine, writerDB, 1, func(_ int, b *BlockGen) {
		b.SetCoinbase(coinbase)
		for _, tx := range txs {
			b.AddTx(tx)
		}
	})
	wire, err := rlp.EncodeToBytes(blocks[0])
	require.NoError(t, err)
	block := new(types.Block)
	require.NoError(t, rlp.DecodeBytes(wire, block))
	require.Equal(t, blocks[0].Hash(), block.Hash())
	require.Len(t, block.Transactions(), len(txs))
	require.Equal(t, block.TxHash(), types.DeriveSha(types.Transactions(txs), trie.NewStackTrie(nil)))

	readerDB := rawdb.NewMemoryDatabase()
	genesis.MustCommit(readerDB)
	chain, err := NewBlockChain(readerDB, nil, config, engine, vm.Config{}, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	_, err = chain.InsertChain(types.Blocks{block})
	require.NoError(t, err)
	require.Equal(t, block.Hash(), chain.CurrentBlock().Hash())

	persisted := rawdb.ReadBlock(readerDB, block.Hash(), block.NumberU64())
	require.NotNil(t, persisted)
	require.Equal(t, block.Hash(), persisted.Hash())
	receipts := rawdb.ReadReceipts(readerDB, block.Hash(), block.NumberU64(), config)
	require.Len(t, receipts, len(txs))
	require.Equal(t, block.ReceiptHash(), types.DeriveSha(receipts, trie.NewStackTrie(nil)))
	require.Equal(t, block.Bloom(), types.CreateBloom(receipts))
	require.Equal(t, block.GasUsed(), receipts[len(receipts)-1].CumulativeGasUsed)
	var logIndex uint
	var tags []byte
	var cumulative uint64
	for i, receipt := range receipts {
		tx := txs[i]
		stored, _, _, index := rawdb.ReadTransaction(readerDB, tx.Hash())
		require.NotNil(t, stored)
		require.Equal(t, tx.Hash(), stored.Hash())
		require.EqualValues(t, i, index)
		require.Equal(t, tx.Hash(), receipt.TxHash)
		require.Equal(t, tx.Type(), receipt.Type)
		require.EqualValues(t, i, receipt.TransactionIndex)
		require.Equal(t, originalReceipts[0][i].GasUsed, receipt.GasUsed)
		cumulative += receipt.GasUsed
		require.Equal(t, cumulative, receipt.CumulativeGasUsed)
		if i == 2 || i == 4 {
			require.EqualValues(t, types.ReceiptStatusFailed, receipt.Status)
			require.Empty(t, receipt.Logs)
		} else {
			require.EqualValues(t, types.ReceiptStatusSuccessful, receipt.Status)
		}
		if tx.Type() == types.BundleTxType {
			require.Zero(t, receipt.ContractAddress)
			for _, item := range tx.BundleTransactions() {
				storedInner, _, _, _ := rawdb.ReadTransaction(readerDB, item.Tx.Hash())
				require.Nil(t, storedInner)
			}
		}
		for _, event := range receipt.Logs {
			require.Equal(t, block.Hash(), event.BlockHash)
			require.Equal(t, receipt.TxHash, event.TxHash)
			require.Equal(t, receipt.TransactionIndex, event.TxIndex)
			require.Equal(t, logIndex, event.Index)
			require.Equal(t, recorder, event.Address)
			require.Equal(t, []common.Hash{{31: 0x2a}}, event.Topics)
			tags = append(tags, event.Data[31])
			logIndex++
		}
	}
	require.Equal(t, []byte{1, 2, 3, 7, 9}, tags)

	require.NoError(t, chain.StateCache().TrieDB().Commit(block.Root(), false, nil))
	reloaded, err := state.New(block.Root(), state.NewDatabase(readerDB), nil)
	require.NoError(t, err)
	require.EqualValues(t, 14, reloaded.GetNonce(addr(a)))
	require.EqualValues(t, 26, reloaded.GetNonce(addr(b)))
	require.EqualValues(t, 33, reloaded.GetNonce(addr(c)))
	require.EqualValues(t, 43, reloaded.GetNonce(addr(d)))
	require.Equal(t, big.NewInt(21), reloaded.GetBalance(addr(b)))
	require.Equal(t, big.NewInt(3), reloaded.GetBalance(addr(c)))
	require.Equal(t, big.NewInt(6), reloaded.GetBalance(recorder))
	require.Equal(t, big.NewInt(0), reloaded.GetBalance(reverter))
	require.Equal(t, big.NewInt(0), reloaded.GetBalance(coinbase))
	require.Equal(t, []byte{1}, reloaded.GetCode(crypto.CreateAddress(addr(b), 21)))
	require.False(t, reloaded.Exist(crypto.CreateAddress(addr(b), 23)))
	require.Equal(t, common.BytesToHash(addr(b).Bytes()), reloaded.GetState(recorder, common.Hash{}))
	require.Equal(t, common.BytesToHash(addr(b).Bytes()), reloaded.GetState(recorder, common.Hash{31: 1}))
	require.Equal(t, common.Hash{31: 1}, reloaded.GetState(recorder, common.Hash{31: 2}))
	require.Equal(t, common.Hash{31: 9}, reloaded.GetState(recorder, common.Hash{31: 3}))

	replay, privateRepo, err := chain.StateAt(parent.Root())
	require.NoError(t, err)
	replayedReceipts, _, _, gas, err := chain.Processor().Process(block, replay, privateRepo, vm.Config{})
	require.NoError(t, err)
	require.Equal(t, block.Root(), replay.IntermediateRoot(true))
	require.Equal(t, block.GasUsed(), gas)
	require.Equal(t, block.ReceiptHash(), types.DeriveSha(replayedReceipts, trie.NewStackTrie(nil)))
}

func TestBundleFailureAndGas(t *testing.T) {
	config := bundleTestConfig()
	signer := types.LatestSigner(config)
	a, b := bundleTestKey(t), bundleTestKey(t)
	aAddr, bAddr := crypto.PubkeyToAddress(a.PublicKey), crypto.PubkeyToAddress(b.PublicKey)
	target, revert, loop := common.Address{19: 0xb0}, common.Address{19: 0xb1}, common.Address{19: 0xb2}
	const budget = 30000
	for _, tc := range []struct {
		name      string
		position  int
		to        common.Address
		value     int64
		failedGas uint64
	}{
		{"first and out of gas", 0, loop, 0, budget},
		{"middle and revert", 1, revert, 0, params.TxGas + 6},
		{"last and insufficient funds", 2, target, 100, params.TxGas},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := bundleTestState(t)
			db.SetNonce(aAddr, 10)
			db.SetNonce(bAddr, 20)
			db.AddBalance(bAddr, big.NewInt(10))
			db.SetCode(revert, common.FromHex("0x60006000fd"))
			db.SetCode(loop, common.FromHex("0x5b600056"))
			db.Finalise(true)
			txs := make([]*types.Transaction, 3)
			for i := range txs {
				to, value := target, int64(1)
				if i == tc.position {
					to, value = tc.to, tc.value
				}
				txs[i] = types.MustSignNewTx(b, signer, &types.LegacyTx{Nonce: 20 + uint64(i), To: &to, Value: big.NewInt(value), Gas: budget})
			}
			bundle := bundleTestEnvelope(signer, a, 10, budget*3, txs...)
			header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1), Coinbase: common.Address{19: 0xaa}}
			used := uint64(42)
			gp := new(GasPool).AddGas(budget * 3)
			receipt, err := bundleTestApply(config, db, header, gp, &used, bundle)
			require.NoError(t, err)
			require.EqualValues(t, types.ReceiptStatusFailed, receipt.Status)
			require.Empty(t, receipt.Logs)
			wantGas := uint64(tc.position)*params.TxGas + tc.failedGas
			require.Equal(t, wantGas, receipt.GasUsed)
			require.Equal(t, wantGas+42, used)
			require.Equal(t, used, receipt.CumulativeGasUsed)
			require.Equal(t, budget*3-wantGas, gp.Gas())
			require.EqualValues(t, 11, db.GetNonce(aAddr))
			require.EqualValues(t, 23, db.GetNonce(bAddr))
			require.Equal(t, big.NewInt(10), db.GetBalance(bAddr))
			require.Equal(t, big.NewInt(0), db.GetBalance(target))
			require.Equal(t, big.NewInt(0), db.GetBalance(header.Coinbase))
		})
	}
}

func TestBundleValidationNoMutation(t *testing.T) {
	config := bundleTestConfig()
	signer := types.LatestSigner(config)
	a, b, c := bundleTestKey(t), bundleTestKey(t), bundleTestKey(t)
	aAddr, bAddr, cAddr := crypto.PubkeyToAddress(a.PublicKey), crypto.PubkeyToAddress(b.PublicKey), crypto.PubkeyToAddress(c.PublicKey)
	to := common.Address{19: 0xcc}
	makeTx := func(key *ecdsa.PrivateKey, signer types.Signer, nonce, gas uint64, to common.Address) *types.Transaction {
		return types.MustSignNewTx(key, signer, &types.LegacyTx{Nonce: nonce, Gas: gas, To: &to, Value: big.NewInt(1)})
	}
	good := makeTx(b, signer, 20, params.TxGas, to)
	last := makeTx(c, signer, 30, params.TxGas, to)
	private := makeTx(c, signer, 30, params.TxGas, to)
	private.SetPrivate()
	const gas = 100000
	for _, tc := range []struct {
		name     string
		number   int64
		blockGas uint64
		tx       *types.Transaction
		err      error
	}{
		{"last signature", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, types.NewTx(&types.LegacyTx{Nonce: 30, Gas: params.TxGas, To: &to})), types.ErrInvalidSig},
		{"last nonce high", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, makeTx(c, signer, 31, params.TxGas, to)), ErrNonceTooHigh},
		{"last nonce low", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, makeTx(c, signer, 29, params.TxGas, to)), ErrNonceTooLow},
		{"gap", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, makeTx(b, signer, 22, params.TxGas, to)), ErrInvalidBundle},
		{"duplicate nonce", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, good), ErrInvalidBundle},
		{"overflow nonce", 1, gas, bundleTestEnvelope(signer, a, math.MaxUint64, gas, good), ErrInvalidBundle},
		{"chain ID", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, makeTx(c, types.LatestSignerForChainID(big.NewInt(5)), 30, params.TxGas, to)), types.ErrInvalidChainId},
		{"private", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, private), types.ErrTxTypeNotSupported},
		{"privacy marker", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, makeTx(c, signer, 30, params.TxGas, common.QuorumPrivacyPrecompileContractAddress())), types.ErrTxTypeNotSupported},
		{"intrinsic", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, makeTx(c, signer, 30, params.TxGas-1, to)), ErrIntrinsicGas},
		{"nested", 1, gas, bundleTestEnvelope(signer, a, 10, gas, good, bundleTestEnvelope(signer, c, 30, gas, last)), types.ErrTxTypeNotSupported},
		{"envelope gas", 1, gas, bundleTestEnvelope(signer, a, 10, 2*params.TxGas-1, good, last), ErrInvalidBundle},
		{"sum overflow", 1, math.MaxUint64, bundleTestEnvelope(signer, a, 10, math.MaxUint64, makeTx(b, signer, 20, math.MaxUint64, to), last), ErrInvalidBundle},
		{"block gas", 1, gas - 1, bundleTestEnvelope(signer, a, 10, gas, good, last), ErrGasLimitReached},
		{"before activation", 0, gas, bundleTestEnvelope(signer, a, 10, gas, good, last), ErrTxTypeNotSupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := bundleTestState(t)
			for address, nonce := range map[common.Address]uint64{aAddr: 10, bAddr: 20, cAddr: 30} {
				db.SetNonce(address, nonce)
				db.SetBalance(address, big.NewInt(100))
			}
			root := db.IntermediateRoot(true)
			header := &types.Header{Number: big.NewInt(tc.number), Difficulty: big.NewInt(1)}
			gp := new(GasPool).AddGas(tc.blockGas)
			used := uint64(42)
			receipt, err := bundleTestApply(config, db, header, gp, &used, tc.tx)
			require.ErrorIs(t, err, tc.err)
			require.Nil(t, receipt)
			require.Equal(t, tc.blockGas, gp.Gas())
			require.EqualValues(t, 42, used)
			require.Equal(t, root, db.IntermediateRoot(true))
		})
	}
}

func TestBundleRejectsUnsupportedFlagsBeforeExecution(t *testing.T) {
	config := bundleTestConfig()
	signer := types.LatestSigner(config)
	a, b := bundleTestKey(t), bundleTestKey(t)
	aAddr, bAddr := crypto.PubkeyToAddress(a.PublicKey), crypto.PubkeyToAddress(b.PublicKey)
	to := common.Address{19: 0xcc}
	first := types.MustSignNewTx(b, signer, &types.LegacyTx{To: &to, Gas: 100000})
	last := types.MustSignNewTx(b, signer, &types.LegacyTx{Nonce: 1, To: &to, Gas: 100000})
	gas := first.Gas() + last.Gas()

	for _, flags := range []uint64{types.BundleTxFlagAllowFailure, 1 << 63} {
		t.Run(fmt.Sprintf("%#x", flags), func(t *testing.T) {
			bundle := types.MustSignNewTx(a, signer, &types.BundleTx{
				Gas: gas, Transactions: []types.BundleTxItem{{Tx: first}, {Flags: flags, Tx: last}},
			})
			db := bundleTestState(t)
			db.SetCode(to, common.FromHex("0x600160005500")) // SSTORE then STOP.
			root := db.IntermediateRoot(true)
			db.Prepare(bundle.Hash(), common.Hash{}, 0)
			tracer := vm.NewStructLogger(nil)
			header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1)}
			gp := new(GasPool).AddGas(gas)
			used := uint64(42)
			receipt, _, err := ApplyTransaction(config, nil, &header.Coinbase, gp, db, nil, header, bundle, &used,
				vm.Config{Debug: true, Tracer: tracer}, false, nil, false)
			require.ErrorIs(t, err, ErrUnsupportedBundleTxFlags)
			require.ErrorIs(t, err, ErrInvalidBundle)
			require.Nil(t, receipt)
			require.Empty(t, tracer.StructLogs())
			require.Zero(t, db.GetNonce(aAddr))
			require.Zero(t, db.GetNonce(bAddr))
			require.Equal(t, gas, gp.Gas())
			require.EqualValues(t, 42, used)
			require.Equal(t, root, db.IntermediateRoot(true))
		})
	}
}

type bundleCodeErrorDB struct {
	state.Database
	err error
}

func (db bundleCodeErrorDB) ContractCode(common.Hash, common.Hash) ([]byte, error) {
	return nil, db.err
}

func TestBundleInternalStateError(t *testing.T) {
	config := bundleTestConfig()
	signer := types.LatestSigner(config)
	key := bundleTestKey(t)
	from := crypto.PubkeyToAddress(key.PublicKey)
	target := common.Address{19: 0xaa}
	db := rawdb.NewMemoryDatabase()
	genesis := &Genesis{Config: config, Alloc: GenesisAlloc{target: {Balance: big.NewInt(0), Code: []byte{0}}}}
	parent := genesis.MustCommit(db)
	cause := errors.New("injected code database failure")
	work, err := state.New(parent.Root(), bundleCodeErrorDB{state.NewDatabase(db), cause}, nil)
	require.NoError(t, err)
	inner := types.MustSignNewTx(key, signer, &types.LegacyTx{Nonce: 1, To: &target, Gas: params.TxGas})
	bundle := bundleTestEnvelope(signer, key, 0, params.TxGas, inner)
	header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1)}
	gp := new(GasPool).AddGas(params.TxGas)
	var used uint64
	receipt, err := bundleTestApply(config, work, header, gp, &used, bundle)
	require.ErrorIs(t, err, ErrBundleProcessing)
	require.ErrorIs(t, err, cause)
	require.Nil(t, receipt)
	require.Zero(t, work.GetNonce(from))
	require.Equal(t, params.TxGas, gp.Gas())
	require.Zero(t, used)
}

func TestBundleTxPool(t *testing.T) {
	config := bundleTestConfig()
	signer := types.LatestSigner(config)
	pool, a := setupTxPoolWithConfig(config)
	defer pool.Stop()
	b := bundleTestKey(t)
	aAddr, bAddr := crypto.PubkeyToAddress(a.PublicKey), crypto.PubkeyToAddress(b.PublicKey)
	to := common.Address{19: 0xab}
	makeTx := func(nonce uint64) *types.Transaction {
		return types.MustSignNewTx(b, signer, &types.LegacyTx{Nonce: nonce, To: &to, Gas: params.TxGas})
	}
	future := bundleTestEnvelope(signer, a, 1, params.TxGas, makeTx(3))
	inner := makeTx(0)
	pending := bundleTestEnvelope(signer, a, 0, params.TxGas, inner)
	unsupported := types.MustSignNewTx(a, signer, &types.BundleTx{
		Gas: params.TxGas, Transactions: []types.BundleTxItem{{Flags: types.BundleTxFlagAllowFailure, Tx: inner}},
	})
	require.ErrorIs(t, pool.AddLocal(unsupported), ErrUnsupportedBundleTxFlags)
	require.NoError(t, pool.AddLocal(future))
	require.Equal(t, TxStatusQueued, pool.Status([]common.Hash{future.Hash()})[0])
	require.NoError(t, pool.AddLocal(pending))
	require.Equal(t, []TxStatus{TxStatusPending, TxStatusPending, TxStatusUnknown}, pool.Status([]common.Hash{pending.Hash(), future.Hash(), inner.Hash()}))
	require.ErrorIs(t, pool.AddLocal(bundleTestEnvelope(signer, a, 0, params.TxGas, makeTx(1))), ErrReplaceUnderpriced)
	require.ErrorIs(t, pool.AddLocal(bundleTestEnvelope(signer, a, 2, params.TxGas-1, inner)), ErrInvalidBundle)
	require.NoError(t, pool.AddLocal(inner))

	// Another top-level transaction consumes B's nonce before the bundle.
	head := pool.chain.CurrentBlock().Header()
	pool.mu.Lock()
	pool.currentState.SetNonce(bAddr, 1)
	pool.mu.Unlock()
	<-pool.requestReset(nil, head)
	require.Equal(t, []TxStatus{TxStatusUnknown, TxStatusQueued, TxStatusUnknown}, pool.Status([]common.Hash{pending.Hash(), future.Hash(), inner.Hash()}))
	require.ErrorIs(t, pool.AddLocal(pending), ErrNonceTooLow)

	// A subsequently included bundle consumes both A's nonce and B's nonce.
	next := bundleTestEnvelope(signer, a, 0, params.TxGas, makeTx(1))
	require.NoError(t, pool.AddLocal(next))
	pool.mu.Lock()
	pool.currentState.SetNonce(aAddr, 1)
	pool.currentState.SetNonce(bAddr, 2)
	pool.mu.Unlock()
	<-pool.requestReset(nil, head)
	require.False(t, pool.Has(next.Hash()))
	require.ErrorIs(t, pool.AddLocal(makeTx(1)), ErrNonceTooLow)
	require.NoError(t, validateTxPoolInternals(pool))
}

func BenchmarkBundleExecution(b *testing.B) {
	handler := log.Root().GetHandler()
	log.Root().SetHandler(log.DiscardHandler())
	b.Cleanup(func() { log.Root().SetHandler(handler) })
	config := bundleTestConfig()
	signer := types.LatestSigner(config)
	author, user := bundleTestKey(b), bundleTestKey(b)
	dst, revert := common.Address{19: 0xda}, common.Address{19: 0xdb}
	base := bundleTestState(b)
	base.SetCode(revert, common.FromHex("0x60006000fd"))
	base.Finalise(true)
	header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1)}
	for _, count := range []int{2, 8, 16, 32} {
		for _, mode := range []string{"success", "fail-first", "fail-last", "standalone"} {
			b.Run(fmt.Sprintf("%d/%s", count, mode), func(b *testing.B) {
				const limit = 22000
				txs := make([]*types.Transaction, count)
				for i := range txs {
					to := dst
					if (mode == "fail-first" && i == 0) || (mode == "fail-last" && i == count-1) {
						to = revert
					}
					txs[i] = types.MustSignNewTx(user, signer, &types.LegacyTx{Nonce: uint64(i), To: &to, Gas: limit})
				}
				gas := uint64(count * limit)
				envelope := bundleTestEnvelope(signer, author, 0, gas, txs...)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					db, gp := base.Copy(), new(GasPool).AddGas(gas)
					var used uint64
					if mode == "standalone" {
						for _, tx := range txs {
							if _, err := bundleTestApply(config, db, header, gp, &used, tx); err != nil {
								b.Fatal(err)
							}
						}
					} else if _, err := bundleTestApply(config, db, header, gp, &used, envelope); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestBundleSenderAccountChanges(t *testing.T) {
	config := bundleTestConfig()
	signer := types.LatestSigner(config)
	a, b := bundleTestKey(t), bundleTestKey(t)
	aAddr, bAddr := crypto.PubkeyToAddress(a.PublicKey), crypto.PubkeyToAddress(b.PublicKey)
	beneficiary, reverter := common.Address{19: 0xa5}, common.Address{19: 0xa6}
	suicideCode := append(append([]byte{byte(vm.PUSH20)}, beneficiary.Bytes()...), byte(vm.SELFDESTRUCT))
	createCode := common.FromHex("0x600060006000f05000")

	for _, tc := range []struct {
		name        string
		code        []byte
		revert      bool
		wantNonce   uint64
		wantBalance int64
		wantCode    bool
	}{
		{"selfdestruct", suicideCode, false, 8, 3, false},
		{"selfdestruct rolled back", suicideCode, true, 8, 0, true},
		{"create increments sender nonce", createCode, false, 9, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := bundleTestState(t)
			db.SetNonce(aAddr, 7)
			db.SetBalance(aAddr, big.NewInt(3))
			db.SetCode(aAddr, tc.code)
			db.SetState(aAddr, common.Hash{}, common.Hash{31: 1})
			db.SetCode(reverter, common.FromHex("0x60006000fd"))
			db.Finalise(true)
			txs := []*types.Transaction{
				types.MustSignNewTx(a, signer, &types.LegacyTx{Nonce: 7, To: &aAddr, Gas: 100000}),
			}
			if tc.revert {
				txs = append(txs, types.MustSignNewTx(b, signer, &types.LegacyTx{Nonce: 1, To: &reverter, Gas: 100000}))
			}
			bundle := bundleTestEnvelope(signer, b, 0, 200000, txs...)
			header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1)}
			var used uint64
			receipt, err := bundleTestApply(config, db, header, new(GasPool).AddGas(200000), &used, bundle)
			require.NoError(t, err)
			require.Equal(t, tc.revert, receipt.Status == types.ReceiptStatusFailed)
			require.Equal(t, tc.wantNonce, db.GetNonce(aAddr))
			require.Equal(t, big.NewInt(tc.wantBalance), db.GetBalance(beneficiary))
			require.Equal(t, tc.wantCode, len(db.GetCode(aAddr)) != 0)
			require.Equal(t, tc.wantCode, db.GetState(aAddr, common.Hash{}) != (common.Hash{}))
			if tc.revert {
				require.EqualValues(t, 2, db.GetNonce(bAddr))
				require.Equal(t, big.NewInt(3), db.GetBalance(aAddr))
			}
		})
	}
}

func TestBundleInvalidBlockAndStandaloneIndex(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fork    int64
		flags   uint64
		wantErr error
	}{
		{"before activation", 3, 0, ErrTxTypeNotSupported},
		{"stale inner nonce", 1, 0, ErrNonceTooLow},
		{"unsupported flags", 1, types.BundleTxFlagAllowFailure, ErrUnsupportedBundleTxFlags},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := bundleTestConfig()
			config.BundleTxBlock = big.NewInt(tc.fork)
			signer := types.LatestSigner(config)
			a, b := bundleTestKey(t), bundleTestKey(t)
			to := common.Address{19: 0xe7}
			inner := types.MustSignNewTx(b, signer, &types.LegacyTx{To: &to, Gas: params.TxGas})
			bundle := bundleTestEnvelope(signer, a, 0, params.TxGas, inner)
			if tc.flags != 0 {
				validInner := types.MustSignNewTx(b, signer, &types.LegacyTx{Nonce: 1, To: &to, Gas: params.TxGas})
				bundle = types.MustSignNewTx(a, signer, &types.BundleTx{
					Gas: params.TxGas, Transactions: []types.BundleTxItem{{Flags: tc.flags, Tx: validInner}},
				})
			}
			genesis := &Genesis{Config: config, GasLimit: 500000, Difficulty: big.NewInt(1)}
			engine := ethash.NewFaker()
			writer := rawdb.NewMemoryDatabase()
			root := genesis.MustCommit(writer)
			blocks, _ := GenerateChain(config, root, engine, writer, 2, func(i int, block *BlockGen) {
				if i == 0 {
					block.AddTx(inner)
				} else {
					block.AddUncheckedTx(bundle)
				}
			})
			reader := rawdb.NewMemoryDatabase()
			genesis.MustCommit(reader)
			chain, err := NewBlockChain(reader, nil, config, engine, vm.Config{}, nil, nil, nil)
			require.NoError(t, err)
			defer chain.Stop()
			_, err = chain.InsertChain(types.Blocks{blocks[0]})
			require.NoError(t, err)
			encoded, err := rlp.EncodeToBytes(blocks[1])
			require.NoError(t, err)
			candidate := new(types.Block)
			require.NoError(t, rlp.DecodeBytes(encoded, candidate))
			_, err = chain.InsertChain(types.Blocks{candidate})
			require.ErrorIs(t, err, tc.wantErr)
			require.Equal(t, blocks[0].Hash(), chain.CurrentBlock().Hash())
			stored, hash, _, index := rawdb.ReadTransaction(reader, inner.Hash())
			require.NotNil(t, stored)
			require.Equal(t, inner.Hash(), stored.Hash())
			require.Equal(t, blocks[0].Hash(), hash)
			require.Zero(t, index)
			stored, _, _, _ = rawdb.ReadTransaction(reader, bundle.Hash())
			require.Nil(t, stored)
		})
	}
}
