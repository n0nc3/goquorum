package params

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBundleForkConfiguration(t *testing.T) {
	old := *AllEthashProtocolChanges
	old.IsQuorum = true
	old.EnableGasPriceBlock = nil
	updated := old
	updated.BundleTxBlock = big.NewInt(10)

	require.False(t, old.IsBundleTx(big.NewInt(10)))
	require.NoError(t, updated.CheckConfigForkOrder())
	require.False(t, updated.IsBundleTx(big.NewInt(9)))
	require.True(t, updated.IsBundleTx(big.NewInt(10)))
	require.Nil(t, old.CheckCompatible(&updated, 9, false))
	err := old.CheckCompatible(&updated, 10, false)
	require.NotNil(t, err)
	require.Equal(t, "Bundle transaction fork block", err.What)
	require.EqualValues(t, 9, err.RewindTo)

	bad := updated
	bad.ByzantiumBlock = big.NewInt(11)
	require.Error(t, bad.CheckConfigForkOrder())
	bad = updated
	bad.EnableGasPriceBlock = big.NewInt(10)
	require.Error(t, bad.CheckConfigForkOrder())
	bad = updated
	bad.IsQuorum = false
	require.Error(t, bad.CheckConfigForkOrder())
}
