import { Skeleton } from "antd";

export function LoadingState() {
  return (
    <div className="panel">
      <Skeleton active paragraph={{ rows: 8 }} />
    </div>
  );
}
