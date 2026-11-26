package component

import (
	"context"

	"service/model"
)

// Resolver obtains private references from the persisted child/Run association.
// No URL, object key, owner or model-supplied identifier is accepted here.
type PrivateReferenceResolver interface {
	Resolve(context.Context, string, int64) ([]PrivateReferenceImage, error)
}

type PrivateReferenceImage struct {
	MIMEType string
	Data     []byte `json:"-"`
}

type AgentImageManifest = model.AgentImageManifest
type AgentStoredImage = model.AgentStoredImage
type AgentStoredObject = model.AgentStoredObject

// AgentImageStorage stores only generated private objects. The task processor
// supplies the already resolved full key; implementations must not add a prefix.
type AgentImageStorage interface {
	Put(context.Context, string, string, []byte) error
}

const (
	AgentDrawMaxImageBytes = 20 << 20
	AgentDrawMaxInputBytes = 40 << 20
	AgentDrawMaxPixels     = 32_000_000
)

type agentDrawError struct {
	code      string
	uncertain bool
}

func (e *agentDrawError) Error() string { return "Agent 绘图暂不可用" }
