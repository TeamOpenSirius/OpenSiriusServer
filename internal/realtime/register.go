package realtime

import (
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/deps"
)

/////////////////// Hub Registration ///////////////////

// RegisterAllHubs constructs and registers ICommonHub, ICircleHub, and IMultiLiveHub
// with all methods declared in internal/protocol/realtime_methods_gen.go.
func RegisterAllHubs(svc *deps.Deps, register func(*magicgonion.HubBuilder)) {
	register(NewCommonHub(svc).Builder())
	register(NewCircleHub(svc).Builder())
	register(NewMultiLiveHub(svc).Builder())
}
