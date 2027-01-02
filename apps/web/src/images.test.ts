import { describe, expect, it } from "vitest";
import { imageSrc } from "./images.js";

describe("imageSrc", () => {
  it("routes remote cover art through the local image cache", () => {
    const poster = "https://image.tmdb.org/t/p/w500/poster.jpg";
    expect(imageSrc(poster)).toBe(`/api/v1/images?url=${encodeURIComponent(poster)}`);
    expect(imageSrc("https://artworks.thetvdb.com/banners/p.jpg")).toBe(`/api/v1/images?url=${encodeURIComponent("https://artworks.thetvdb.com/banners/p.jpg")}`);
  });
  it("leaves local artwork, data URLs and unknown hosts unchanged", () => {
    expect(imageSrc("/api/v1/library/item/artwork/poster?v=1")).toBe("/api/v1/library/item/artwork/poster?v=1");
    expect(imageSrc("data:image/png;base64,abc")).toBe("data:image/png;base64,abc");
    expect(imageSrc("https://example.com/poster.jpg")).toBe("https://example.com/poster.jpg");
    expect(imageSrc(undefined)).toBeUndefined();
  });
});
