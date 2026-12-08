package browserscale

import (
	"context"

	"github.com/browserscale/browserscale-go/generated"
)

// ReadCanvasOpts customizes a [Page.ReadCanvasWith] call.
// Zero/empty values mean "use the server default".
type ReadCanvasOpts struct {
	// Format is the output encoding.
	// "" or "png" (default), "jpeg", "webp", or "rgba" for the raw
	// unpremultiplied RGBA pixel buffer.
	Format string

	// Quality is the encode quality 0-100 for "jpeg"/"webp" (ignored otherwise).
	// 0 = server default (90).
	Quality int32

	// SX, SY, SW, SH is an optional sub-rectangle in canvas pixels (mirrors
	// getImageData(sx, sy, sw, sh)). The full canvas is read when SW/SH <= 0.
	SX, SY, SW, SH int32
}

// ReadCanvas reads the pixels of a <canvas> element directly in the renderer,
// bypassing the origin-clean (tainted) security check and without executing any
// page JavaScript — so cross-origin/tainted canvases (common in captchas) read
// fine where a normal toDataURL / getImageData would throw a SecurityError.
//
// @param target - locator for the <canvas>; [CSS], [JS] or a reference
//
//	([At] coordinates are not valid — a real element is required)
//
// @returns *ReadCanvasResult with the base64 image in DataBase64, the canvas
//
//	Width/Height, the canvas's Ref and Frame and the OriginClean flag
//
// @throws container_not_found - a container given with [Locator.In] is not on
// the page; the message names the link of the chain that was missing
// @throws outside_scope - a [JS] target returned an element outside the element
// it was confined to with [Locator.In]
// @throws [StaleRefError] - the target or a container is a reference whose
// element is gone (code "stale_ref")
// @throws not_found - no element matched the locator
// @throws not_element - the expression was truthy but did not yield an element
// @throws not_readable - the target was found but is not a readable canvas
//
// A target that is empty, uses At(x, y) or names several things at once is
// rejected before anything is sent.
//
// @see [CommandError] for recovering the code with errors.As
//
// @see [Page.ReadCanvasWith] for format, quality, or a sub-rectangle
//
// @example
//
//	res, err := page.ReadCanvas(ctx, browserscale.CSS("#game canvas"))
//	if err != nil {
//	    log.Fatal(err)
//	}
//	img, _ := base64.StdEncoding.DecodeString(res.DataBase64)
//	os.WriteFile("canvas.png", img, 0o644)
func (p *Page) ReadCanvas(ctx context.Context, target *Locator) (*ReadCanvasResult, error) {
	return p.readCanvasWith(ctx, target, ReadCanvasOpts{})
}

// ReadCanvasWith is the customizable variant of [Page.ReadCanvas].
//
// @inheritDoc [Page.ReadCanvas]
// @param opts - format, quality, and sub-rectangle; see [ReadCanvasOpts]
//
// @example
//
//	// Read the left half of the canvas as JPEG at quality 80.
//	res, err := page.ReadCanvasWith(ctx, browserscale.CSS("canvas"),
//	    browserscale.ReadCanvasOpts{Format: "jpeg", Quality: 80, SW: 150, SH: 300})
func (p *Page) ReadCanvasWith(ctx context.Context, target *Locator, opts ReadCanvasOpts) (*ReadCanvasResult, error) {
	return p.readCanvasWith(ctx, target, opts)
}

func (p *Page) readCanvasWith(ctx context.Context, target *Locator, o ReadCanvasOpts) (*ReadCanvasResult, error) {
	// A real <canvas> is required — At(x,y) coordinates are not valid here.
	if err := target.validateTarget("ReadCanvas", false); err != nil {
		return nil, err
	}

	req := &generated.ReadCanvasRequest{
		SessionId:    p.sessionId,
		PageId:       p.id,
		SessionToken: p.sessionToken,
		Ref:          strPtr(target.ref),
		Selector:     strPtr(target.selector),
		JsExpression: strPtr(target.jsExpression),
		In:           target.chain(),
		Format:       strPtr(o.Format),
		Quality:      intPtr(o.Quality),
	}
	if o.SW > 0 && o.SH > 0 {
		req.Sx = intPtr(o.SX)
		req.Sy = intPtr(o.SY)
		req.Sw = intPtr(o.SW)
		req.Sh = intPtr(o.SH)
	}

	resp, err := p.client.ReadCanvas(ctx, req)
	if err != nil {
		return nil, err
	}
	out := &ReadCanvasResult{
		Success:     resp.Success,
		Ref:         refLocator(resp.Ref, resp.Frame),
		Frame:       frameRefFromProto(resp.Frame),
		DataBase64:  resp.DataBase64,
		Width:       resp.Width,
		Height:      resp.Height,
		OriginClean: resp.OriginClean,
	}
	if e := commandErrorFrom("readCanvas", resp.GetError()); e != nil {
		return out, p.checked(ctx, target, e)
	}
	return out, nil
}
