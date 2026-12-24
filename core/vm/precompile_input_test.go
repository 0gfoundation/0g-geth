package vm

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm/precompiles/dasigners"
	"github.com/ethereum/go-ethereum/params"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

var (
	testDASigners = common.HexToAddress("0x1000")
	testW0GBase   = common.HexToAddress("0x1002")
	testCaller    = common.HexToAddress("0xca11e7")
)

func newPrecompileTestEVM(t *testing.T) *EVM {
	statedb, err := state.New(types.EmptyRootHash, state.NewDatabaseForTesting())
	require.NoError(t, err)
	evm := NewEVM(BlockContext{
		BlockNumber: big.NewInt(1),
		CanTransfer: func(StateDB, common.Address, *uint256.Int) bool { return true },
		Transfer:    func(StateDB, common.Address, common.Address, *uint256.Int) {},
	}, statedb, params.TestChainConfig, Config{})
	evm.Origin = testCaller
	return evm
}

func TestPrecompileInvalidInputConsumesAllGas(t *testing.T) {
	da, w0g := NewDASignersPrecompile().abi, NewWrappedA0giBasePrecompile().abi
	pack := func(b []byte, err error) []byte {
		require.NoError(t, err)
		return b
	}
	dirty := func(b []byte, offset int) []byte {
		b = common.CopyBytes(b)
		b[offset] = 0xff
		return b
	}
	overflow := new(big.Int).Lsh(common.Big1, 64)
	isSigner := pack(da.Pack("isSigner", testCaller))
	getSigner := pack(da.Pack("getSigner", []common.Address{testCaller}))
	minterSupply := pack(w0g.Pack("minterSupply", testCaller))
	signer := dasigners.IDASignersSignerDetail{Signer: testCaller, Socket: "\xff", PkG1: dasigners.NewBN254G1Point(make([]byte, 64)), PkG2: dasigners.NewBN254G2Point(make([]byte, 128))}

	for _, tc := range []struct {
		name  string
		to    common.Address
		input []byte
	}{
		{"empty input", testW0GBase, nil},
		{"unknown selector", testW0GBase, []byte{0xde, 0xad, 0xbe, 0xef}},
		{"truncated arguments", testW0GBase, minterSupply[:20]},
		{"dirty address", testW0GBase, dirty(minterSupply, 4)},
		{"dirty address lowest padding byte", testDASigners, dirty(isSigner, 4+11)},
		{"dirty address in array", testDASigners, dirty(getSigner, 4+64)},
		{"invalid utf8", testDASigners, pack(da.Pack("updateSocket", "\xff"))},
		{"invalid utf8 in tuple", testDASigners, pack(da.Pack("registerSigner", signer, signer.PkG1))},
		{"socket too long", testDASigners, pack(da.Pack("updateSocket", strings.Repeat("a", dasigners.MaxSocketLength+1)))},
		{"epoch exceeds uint64", testDASigners, pack(da.Pack("quorumCount", overflow))},
		{"registered epoch exceeds uint64", testDASigners, pack(da.Pack("registeredEpoch", testCaller, overflow))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, gas, err := newPrecompileTestEVM(t).Call(testCaller, tc.to, tc.input, 2_000_000, new(uint256.Int))
			require.Error(t, err)
			require.NotErrorIs(t, err, ErrExecutionReverted)
			require.Zero(t, gas)
		})
	}

	// Unmodified inputs, including ones with trailing data, are still accepted.
	for _, input := range [][]byte{minterSupply, append(common.CopyBytes(minterSupply), 1, 2, 3)} {
		_, gas, err := newPrecompileTestEVM(t).Call(testCaller, testW0GBase, input, 2_000_000, new(uint256.Int))
		require.NoError(t, err)
		require.EqualValues(t, 2_000_000-WrappedA0GIBaseRequiredGasBasic[WrappedA0GIBaseFunctionMinterSupply], gas)
	}
}

func TestPrecompileStaticContext(t *testing.T) {
	input, err := NewDASignersPrecompile().abi.Pack("makeEpoch")
	require.NoError(t, err)

	evm := newPrecompileTestEVM(t)
	_, gas, err := evm.StaticCall(testCaller, testDASigners, input, 2_000_000)
	require.ErrorIs(t, err, ErrWriteProtection)
	require.Zero(t, gas)

	// A plain call made from within a static frame must not write state either.
	evm.interpreter.readOnly = true
	_, gas, err = evm.Call(testCaller, testDASigners, input, 2_000_000, new(uint256.Int))
	require.ErrorIs(t, err, ErrWriteProtection)
	require.Zero(t, gas)
	require.Empty(t, evm.StateDB.GetCode(testDASigners))

	evm.interpreter.readOnly = false
	_, _, err = evm.Call(testCaller, testDASigners, input, 2_000_000, new(uint256.Int))
	require.NoError(t, err)
	require.NotEmpty(t, evm.StateDB.GetCode(testDASigners))
}

// Stateful precompiles are read-only when called via delegatecall or callcode.
func TestPrecompileDelegateCallReadOnly(t *testing.T) {
	da, w0g := NewDASignersPrecompile(), NewWrappedA0giBasePrecompile()
	for name, call := range map[string]func(evm *EVM, caller, to common.Address, input []byte) (uint64, error){
		"callcode": func(evm *EVM, caller, to common.Address, input []byte) (uint64, error) {
			_, gas, err := evm.CallCode(caller, to, input, 2_000_000, new(uint256.Int))
			return gas, err
		},
		"delegatecall": func(evm *EVM, caller, to common.Address, input []byte) (uint64, error) {
			_, gas, err := evm.DelegateCall(caller, testCaller, to, input, 2_000_000, new(uint256.Int))
			return gas, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			evm := newPrecompileTestEVM(t)

			makeEpoch, err := da.abi.Pack("makeEpoch")
			require.NoError(t, err)
			gas, err := call(evm, testCaller, testDASigners, makeEpoch)
			require.ErrorIs(t, err, ErrWriteProtection)
			require.Zero(t, gas)
			require.Zero(t, da.epochNumber(evm))

			setMinterCap, err := w0g.abi.Pack("setMinterCap", testCaller, big.NewInt(10), big.NewInt(5))
			require.NoError(t, err)
			gas, err = call(evm, w0g.getAgency(), testW0GBase, setMinterCap)
			require.ErrorIs(t, err, ErrWriteProtection)
			require.Zero(t, gas)

			epochNumber, err := da.abi.Pack("epochNumber")
			require.NoError(t, err)
			gas, err = call(evm, testCaller, testDASigners, epochNumber)
			require.NoError(t, err)
			require.EqualValues(t, 2_000_000-DASignersRequiredGasBasic[DASignersFunctionEpochNumber], gas)
			require.Empty(t, evm.StateDB.GetCode(testDASigners))
		})
	}
}

func TestBurnExceedingContractBalance(t *testing.T) {
	w0g := NewWrappedA0giBasePrecompile()
	evm := newPrecompileTestEVM(t)

	input, err := w0g.abi.Pack("setMinterCap", testCaller, big.NewInt(10), big.NewInt(5))
	require.NoError(t, err)
	_, _, err = evm.Call(w0g.getAgency(), testW0GBase, input, 2_000_000, new(uint256.Int))
	require.NoError(t, err)

	// The minter has enough supply, but the contract holds no tokens to burn.
	input, err = w0g.abi.Pack("burn", testCaller, big.NewInt(1))
	require.NoError(t, err)
	_, gas, err := evm.Call(w0g.getWA0GI(), testW0GBase, input, 2_000_000, new(uint256.Int))
	require.ErrorIs(t, err, ErrInsufficientBalance)
	require.Zero(t, gas)
	require.True(t, evm.StateDB.GetBalance(w0g.getWA0GI()).IsZero())
}
