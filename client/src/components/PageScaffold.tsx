import type { ReactNode } from "react";
import { Button, Space, Typography } from "antd";

interface PageScaffoldProps {
  title: string;
  description: string;
  actions?: ReactNode;
  children: ReactNode;
}

export function PageScaffold({ title, description, actions, children }: PageScaffoldProps) {
  return (
    <main className="page">
      <div className="page-header">
        <div>
          <Typography.Title level={2}>{title}</Typography.Title>
          <Typography.Text type="secondary">{description}</Typography.Text>
        </div>
        {actions ? <Space wrap>{actions}</Space> : null}
      </div>
      {children}
    </main>
  );
}

export function Panel({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <section className={`panel ${className}`}>{children}</section>;
}

export function ToolbarButton(props: React.ComponentProps<typeof Button>) {
  return <Button size="small" {...props} />;
}
