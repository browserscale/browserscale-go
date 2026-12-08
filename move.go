package browserscale

import (
	"context"

	"github.com/browserscale/browserscale-go/generated"
)

// MoveTo moves the mouse cursor over the given target.
//
// The browser scrolls the target into view first if necessary, then animates
// the cursor along a human-like path to the element's random center area (or to the
// viewport coordinate when target is [At]).
//
// @param target - locator describing where to move; [At] is also valid
//
// @returns *ElementResult with the the element's Ref and Frame,
//
//	post-scroll isVisible, element bounds and the root-viewport (rootX, rootY)
//	where the cursor ended up
//
// @throws container_not_found - a container given with [Locator.In] is not on
// the page; the message names the link of the chain that was missing
// @throws outside_scope - a [JS] target returned an element outside the element
// it was confined to with [Locator.In]
// @throws [StaleRefError] - the target or a container is a reference whose
// element is gone (code "stale_ref")
// @throws not_found - no element matched the locator, so there was nowhere to
// move the cursor. The only semantic failure this call has: once the target is
// located, moving to it cannot be refused
//
// @see [MoveError] for recovering the code with errors.As
//
// @example
//
//	_, err := page.MoveTo(ctx, browserscale.CSS("nav .menu"))
//	if err != nil {
//	    log.Fatal(err)
//	}
func (p *Page) MoveTo(ctx context.Context, target *Locator) (*ElementResult, error) {
	if err := target.validateTarget("MoveTo", true); err != nil {
		return nil, err
	}

	resp, err := p.client.MoveTo(ctx, &generated.MoveToRequest{
		SessionId:    p.sessionId,
		PageId:       p.id,
		SessionToken: p.sessionToken,
		Ref:          strPtr(target.ref),
		Selector:     strPtr(target.selector),
		JsExpression: strPtr(target.jsExpression),
		In:           target.chain(),
		X:            target.x,
		Y:            target.y,
	})
	if err != nil {
		return nil, err
	}
	// A target that could not be located comes back as success=false with a
	// structured detail rather than a gRPC error. Surface it through err as a
	// *MoveError.
	res, moveErr := moveResultFromProto(resp)
	if moveErr != nil {
		return res, p.checked(ctx, target, moveErr)
	}
	return res, nil
}
