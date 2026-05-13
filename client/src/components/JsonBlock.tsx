import { Typography } from "antd";
import { formatJsonEvidence } from "../lib/redaction";

export function JsonBlock({ value, maxHeight = 360 }: { value: unknown; maxHeight?: number }) {
  return (
    <Typography.Paragraph className="json-block" data-testid="json-evidence">
      <pre style={{ maxHeight }}>{formatJsonEvidence(value)}</pre>
    </Typography.Paragraph>
  );
}
