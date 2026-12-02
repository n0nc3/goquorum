package raft

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/consensus/ethash"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/stretchr/testify/require"
)

func TestRaftMinterBundle(t *testing.T) {
	config := *params.AllEthashProtocolChanges
	config.IsQuorum = true
	config.EnableGasPriceBlock = nil
	config.BundleTxBlock = big.NewInt(1)
	keyA, keyB := mustNewNodeKey(t), mustNewNodeKey(t)
	a, b := crypto.PubkeyToAddress(keyA.PublicKey), crypto.PubkeyToAddress(keyB.PublicKey)
	reverter, recipient := common.Address{19: 0x7d}, common.Address{19: 0x7f}
	db := rawdb.NewMemoryDatabase()
	genesis := &core.Genesis{
		Config: &config, Difficulty: big.NewInt(1), GasLimit: 500000,
		Alloc: core.GenesisAlloc{reverter: {Balance: new(big.Int), Code: common.FromHex("0x60006000fd")}},
	}
	parent := genesis.MustCommit(db)
	engine := ethash.NewFaker()
	chain, err := core.NewBlockChain(db, nil, &config, engine, vm.Config{}, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	public, repo, err := chain.StateAt(parent.Root())
	require.NoError(t, err)
	private, err := repo.DefaultState()
	require.NoError(t, err)
	header := &types.Header{
		ParentHash: parent.Hash(), Number: big.NewInt(1), Time: 10,
		GasLimit: parent.GasLimit(), Difficulty: ethash.CalcDifficulty(&config, 10, parent.Header()),
	}
	signer := types.MakeSigner(&config, header.Number)
	inner := types.MustSignNewTx(keyB, signer, &types.LegacyTx{To: &reverter, Gas: 23000})
	bundle := types.MustSignNewTx(keyA, signer, &types.BundleTx{
		ChainID: config.ChainID, Gas: inner.Gas(), Transactions: []types.BundleTxItem{{Tx: inner}},
	})
	// The same inner is independently pending, with a later arrival time.
	raw, err := inner.MarshalBinary()
	require.NoError(t, err)
	standalone := new(types.Transaction)
	require.NoError(t, standalone.UnmarshalBinary(raw))
	next := types.MustSignNewTx(keyB, signer, &types.LegacyTx{Nonce: 1, To: &recipient, Gas: params.TxGas})
	queue := types.NewTransactionsByPriceAndNonce(signer, map[common.Address]types.Transactions{
		a: {bundle}, b: {standalone, next},
	})
	env := &work{config: &config, publicState: public, privateState: private, header: header}
	txs, receipts, privateReceipts, logs, err := env.commitTransactions(queue, chain)
	require.NoError(t, err)
	require.Len(t, txs, 2)
	require.Equal(t, bundle.Hash(), txs[0].Hash())
	require.Equal(t, next.Hash(), txs[1].Hash())
	require.Empty(t, privateReceipts)
	require.Empty(t, logs)
	require.EqualValues(t, types.ReceiptStatusFailed, receipts[0].Status)
	require.EqualValues(t, types.ReceiptStatusSuccessful, receipts[1].Status)
	require.EqualValues(t, 1, public.GetNonce(a))
	require.EqualValues(t, 2, public.GetNonce(b))

	ethash.AccumulateRewards(&config, public, header, nil)
	env.header.Root = public.IntermediateRoot(true)
	block := types.NewBlock(header, txs, nil, receipts, trie.NewStackTrie(nil))
	_, err = chain.InsertChain(types.Blocks{block})
	require.NoError(t, err)
	require.Equal(t, block.Hash(), chain.CurrentBlock().Hash())
}
