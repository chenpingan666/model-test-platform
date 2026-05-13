import type { ReactNode } from "react";
import { Statistic } from "antd";

export interface MetricItem {
  label: string;
  value: ReactNode;
  suffix?: string;
  precision?: number;
  trend?: ReactNode;
}

export function MetricStrip({ metrics }: { metrics: MetricItem[] }) {
  return (
    <div className="metric-strip">
      {metrics.map((metric) => (
        <div className="metric-cell" key={metric.label}>
          <Statistic title={metric.label} value={metric.value as string | number} suffix={metric.suffix} precision={metric.precision} />
          {metric.trend ? <div className="metric-trend">{metric.trend}</div> : null}
        </div>
      ))}
    </div>
  );
}
