package browserscale

import (
	"context"

	"github.com/browserscale/browserscale-go/generated"
)

// DragBy picks up the target and drops it at an offset relative to the
// pickup point.
//
// The source is acquired with the same smart click as [Page.Click] —
// re-located, scrolled into view, settled and hit-tested — so the handle does
// not have to be ready when you call this. The browser then presses the left
// mouse button at a point inside the element, drags along a human-like path to
// (pickupX+offsetX, pickupY+offsetY), and releases. [At] is not a valid
// target — drag needs a real element.
//
// @param target - locator describing the element to pick up
// @param offsetX - horizontal distance to drag, in CSS pixels
// @param offsetY - vertical distance to drag, in CSS pixels
//
// @returns *DragResult with the the element's Ref and Frame and the
//
//	final cursor position (rootX, rootY) where the drop happened
//
// If the pickup itself failed — the handle was not found, or something covered
// it — err is a [*DragError] whose ClickError carries the full occlusion
// detail. Recover it with errors.As.
//
// @throws container_not_found - a container given with [Locator.In] is not on
// the page; the message names the link of the chain that was missing
// @throws outside_scope - a [JS] target returned an element outside the element
// it was confined to with [Locator.In]
// @throws [StaleRefError] - the target or a container is a reference whose
// element is gone (code "stale_ref")
// @throws not_found - no element matched the locator
// @throws not_visible - the handle was found but cannot be seen
// @throws occluded_no_reachable_point - the handle is fully covered, with no
// exposed part left to grab
// @throws occluded_after_evade - a reposition was tried and the handle was still
// covered
// @throws captcha_failed - a captcha held the drag and could not be solved (see
// [CloudBrowser.EnableCaptchaAutoSolve])
//
// @see [DragError] for the occlusion-failure detail
//
// @example
//
//	_, err := page.DragBy(ctx, browserscale.CSS(".slider .handle"), 120, 0)
//	if err != nil {
//	    log.Fatal(err)
//	}
func (p *Page) DragBy(ctx context.Context, target *Locator, offsetX, offsetY float64) (*DragResult, error) {
	return p.drag(ctx, target, &offsetX, &offsetY, nil, nil)
}

// DragTo picks up the target and drops it at absolute root-viewport
// coordinates.
//
// Same gesture and same source acquisition as [Page.DragBy], but the
// drop destination is in page coordinates rather than relative to the pickup
// point.
//
// @param target - locator describing the element to pick up
// @param absoluteX - horizontal drop coordinate in the root viewport
// @param absoluteY - vertical drop coordinate in the root viewport
//
// @returns *DragResult with the the element's Ref and Frame and the
//
//	final cursor position (rootX, rootY) where the drop happened
//
// @throws container_not_found - a container given with [Locator.In] is not on
// the page; the message names the link of the chain that was missing
// @throws outside_scope - a [JS] target returned an element outside the element
// it was confined to with [Locator.In]
// @throws [StaleRefError] - the target or a container is a reference whose
// element is gone (code "stale_ref")
// @throws not_found - no element matched the locator
// @throws not_visible - the handle was found but cannot be seen
// @throws occluded_no_reachable_point - the handle is fully covered, with no
// exposed part left to grab
// @throws occluded_after_evade - a reposition was tried and the handle was still
// covered
// @throws captcha_failed - a captcha held the drag and could not be solved (see
// [CloudBrowser.EnableCaptchaAutoSolve])
//
// @see [DragError] for the occlusion-failure detail
//
// @example
//
//	_, err := page.DragTo(ctx, browserscale.CSS(".card"), 800, 400)
//	if err != nil {
//	    log.Fatal(err)
//	}
func (p *Page) DragTo(ctx context.Context, target *Locator, absoluteX, absoluteY float64) (*DragResult, error) {
	return p.drag(ctx, target, nil, nil, &absoluteX, &absoluteY)
}

func (p *Page) drag(ctx context.Context, target *Locator, ox, oy, ax, ay *float64) (*DragResult, error) {
	if err := target.validateTarget("Drag", false); err != nil {
		return nil, err
	}
	resp, err := p.client.Drag(ctx, &generated.DragRequest{
		SessionId:    p.sessionId,
		PageId:       p.id,
		SessionToken: p.sessionToken,
		Ref:          strPtr(target.ref),
		Selector:     strPtr(target.selector),
		JsExpression: strPtr(target.jsExpression),
		In:           target.chain(),
		OffsetX:      ox,
		OffsetY:      oy,
		AbsoluteX:    ax,
		AbsoluteY:    ay,
	})
	if err != nil {
		return nil, err
	}
	// A failed source pickup comes back as success=false with a structured
	// detail rather than a gRPC error. Surface it through err as a *DragError.
	res, dragErr := dragResultFromProto(resp)
	if dragErr != nil {
		return res, p.checked(ctx, target, dragErr)
	}
	return res, nil
}
