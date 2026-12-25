import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import {
  OverlayFooter,
  OverlayHeader,
  OverlaySubBar,
  OverlaySurface,
} from "./overlay-shell";

describe("OverlaySurface and Quiet Precision overlay chrome", () => {
  it("renders OverlaySurface with framed header, flush sub-bar, and footer slots", () => {
    const html = renderToStaticMarkup(
      <OverlaySurface>
        <OverlayHeader
          title="Shift Overview"
          meta={<span>12h</span>}
          onClose={() => undefined}
        />
        <OverlaySubBar>
          <span>Window controls</span>
        </OverlaySubBar>
        <div>Body content</div>
        <OverlayFooter>
          <span>Keyboard hints</span>
        </OverlayFooter>
      </OverlaySurface>,
    );

    expect(html).toContain('data-slot="overlay-surface"');
    expect(html).toContain('data-slot="overlay-header"');
    expect(html).toContain('data-slot="overlay-subbar"');
    expect(html).toContain('data-slot="overlay-footer"');
    expect(html).toContain("Shift Overview");
    expect(html).toContain("border-b border-border-subtle");
    expect(html).toContain("Esc");
  });

  it("supports unframed OverlayHeader when explicitly requested", () => {
    const html = renderToStaticMarkup(
      <OverlayHeader framed={false} title="Design System" />,
    );
    expect(html).toContain('data-slot="overlay-header"');
    expect(html).toContain("px-1 pb-3 pt-1");
    expect(html).not.toContain("border-b border-border-subtle");
  });
});
