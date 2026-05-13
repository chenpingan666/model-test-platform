import { Tag } from "antd";
import type { HealthStatus, KeyStatus, ResultStatus, RunStatus } from "../types";
import { useI18n } from "../i18n";

const healthColor: Record<HealthStatus, string> = {
  healthy: "success",
  degraded: "warning",
  unhealthy: "error",
  unknown: "default",
};

const runColor: Record<RunStatus, string> = {
  pending: "default",
  queued: "default",
  running: "processing",
  paused: "warning",
  finished: "success",
  failed: "error",
  canceled: "default",
};

const resultColor: Record<ResultStatus, string> = {
  passed: "success",
  failed: "error",
  error: "error",
  skipped: "default",
  canceled: "default",
  timed_out: "warning",
};

const keyColor: Record<KeyStatus, string> = {
  pending: "default",
  active: "success",
  warning: "warning",
  disabled: "default",
  expired: "error",
  unhealthy: "error",
  deleted: "default",
};

export function HealthTag({ status }: { status: HealthStatus }) {
  const { status: labels } = useI18n();
  return <Tag color={healthColor[status]}>{labels.health[status]}</Tag>;
}

export function RunStatusTag({ status }: { status: RunStatus }) {
  const { status: labels } = useI18n();
  return <Tag color={runColor[status]}>{labels.run[status]}</Tag>;
}

export function ResultStatusTag({ status }: { status: ResultStatus }) {
  const { status: labels } = useI18n();
  return <Tag color={resultColor[status]}>{labels.result[status]}</Tag>;
}

export function KeyStatusTag({ status }: { status: KeyStatus }) {
  const { status: labels } = useI18n();
  return <Tag color={keyColor[status]}>{labels.key[status]}</Tag>;
}
