import axios, { AxiosError, type AxiosInstance, type AxiosRequestConfig, type AxiosResponse } from "axios";
import { message } from "antd";
import type { ApiEnvelope } from "../types";
import { REDACTION_MARKER, redactEvidence } from "../lib/redaction";

export interface ApiError {
  message: string;
  requestId: string;
  status?: number;
  code?: string;
  details?: unknown;
}

function createRequestId(): string {
  if (typeof crypto !== "undefined" && "randomUUID" in crypto) {
    return crypto.randomUUID();
  }
  return `req-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

function apiBaseUrl(): string | undefined {
  const value = import.meta.env.VITE_API_BASE_URL?.trim();
  if (!value) {
    return undefined;
  }
  return value.replace(/\/api\/?$/, "");
}

function headerValue(headers: unknown, name: string): string | undefined {
  if (!headers) {
    return undefined;
  }

  if (typeof (headers as { get?: unknown }).get === "function") {
    const value = (headers as { get: (headerName: string) => unknown }).get(name);
    return value == null ? undefined : String(value);
  }

  const entries = Object.entries(headers as Record<string, unknown>);
  const entry = entries.find(([key]) => key.toLowerCase() === name.toLowerCase());
  return entry?.[1] == null ? undefined : String(entry[1]);
}

export const apiClient: AxiosInstance = axios.create({
  baseURL: apiBaseUrl(),
  timeout: 30000,
});

apiClient.interceptors.request.use((config) => {
  const requestId = createRequestId();
  config.headers.set("X-Request-Id", requestId);
  config.headers.set("X-Console-Client", "model-test-platform");

  return config;
});

type ErrorEnvelope = {
  error?: string | {
    code?: string;
    message?: string;
    details?: unknown;
  };
  message?: string;
  code?: string;
  details?: unknown;
  request_id?: string;
  requestId?: string;
};

function parseErrorEnvelope(data: unknown): Pick<ApiError, "code" | "details" | "message"> & { requestId?: string } | null {
  if (!data) {
    return null;
  }

  if (typeof data === "string") {
    return { message: data };
  }

  if (typeof data !== "object") {
    return null;
  }

  const envelope = data as ErrorEnvelope;
  if (typeof envelope.error === "string") {
    return {
      code: envelope.code,
      details: envelope.details,
      message: envelope.error,
      requestId: envelope.request_id || envelope.requestId,
    };
  }

  if (envelope.error && typeof envelope.error === "object") {
    return {
      code: envelope.error.code || envelope.code,
      details: envelope.error.details || envelope.details,
      message: envelope.error.message || envelope.message || envelope.error.code || "Request failed",
      requestId: envelope.request_id || envelope.requestId,
    };
  }

  if (envelope.message || envelope.code) {
    return {
      code: envelope.code,
      details: envelope.details,
      message: envelope.message || envelope.code || "Request failed",
      requestId: envelope.request_id || envelope.requestId,
    };
  }

  return null;
}

export function parseApiError(error: AxiosError<unknown>): ApiError {
  const payload = parseErrorEnvelope(error.response?.data);
  const requestId =
    payload?.requestId ||
    headerValue(error.response?.headers, "X-Request-Id") ||
    headerValue(error.config?.headers, "X-Request-Id") ||
    createRequestId();

  return {
    code: payload?.code,
    details: payload?.details,
    message: payload?.message || error.message || "Request failed",
    requestId,
    status: error.response?.status,
  };
}

apiClient.interceptors.response.use(
  (response: AxiosResponse) => response,
  (error: AxiosError<unknown>) => {
    const apiError = parseApiError(error);
    message.error(`${apiError.message} (${apiError.requestId})`);
    return Promise.reject(apiError);
  },
);

type WireEnvelope<T> = {
  data?: T;
  request_id?: string;
  requestId?: string;
};

function isWireEnvelope<T>(value: unknown): value is WireEnvelope<T> {
  if (!value || typeof value !== "object" || !("data" in value)) {
    return false;
  }

  const keys = Object.keys(value);
  return "request_id" in value || "requestId" in value || keys.every((key) => ["data", "request_id", "requestId"].includes(key));
}

export async function request<T>(config: AxiosRequestConfig): Promise<ApiEnvelope<T>> {
  const response = await apiClient.request<T | WireEnvelope<T>>(config);
  const body = response.data;
  const data = isWireEnvelope<T>(body) ? body.data as T : body as T;
  const requestId =
    (isWireEnvelope<T>(body) && (body.request_id || body.requestId)) ||
    headerValue(response.headers, "X-Request-Id") ||
    headerValue(response.config.headers, "X-Request-Id") ||
    createRequestId();

  return {
    data,
    requestId,
  };
}

export function redactedBodyForTransport<T>(body: T): T {
  return redactEvidence(body);
}

export { REDACTION_MARKER };
