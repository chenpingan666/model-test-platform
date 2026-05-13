import { describe, expect, it } from "vitest";
import { REDACTION_MARKER, redactedBodyForTransport } from "./client";

describe("api client redaction", () => {
  it("redacts known secret fields and bearer values before transport", () => {
    const payload = redactedBodyForTransport({
      authorization: "Bearer sk-live-super-secret-token",
      nested: {
        api_key: "sk-prod-1234567890",
        visible: "model-id",
      },
    });

    expect(payload.authorization).toBe(REDACTION_MARKER);
    expect(payload.nested.api_key).toBe(REDACTION_MARKER);
    expect(payload.nested.visible).toBe("model-id");
  });
});
