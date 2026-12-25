package realtime

import (
	magicgonion "github.com/TeamOpenSirius/MagicGonion"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
)

// RegisterAllHubs constructs and registers ICommonHub, ICircleHub, and IMultiLiveHub
// with all methods declared in pkg/protocol/realtime_methods_gen.go.
func RegisterAllHubs(svc *service.Container, register func(*magicgonion.HubBuilder)) {
	register(NewCommonHub(svc).Builder())
	register(NewCircleHub(svc).Builder())
	register(NewMultiLiveHub(svc).Builder())
}
