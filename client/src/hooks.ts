import { useCallback, useEffect, useRef, useState } from "react";
import { useSetAtom } from "jotai";
import type { ApiEnvelope } from "./types";
import { lastRequestIdAtom } from "./state/appStore";

type PollInterval<T> = number | false | ((data: T | null) => number | false);

interface UseApiResourceOptions<T> {
  pollIntervalMs?: PollInterval<T>;
  hiddenPollIntervalMs?: number | false;
}

export function useApiResource<T>(loader: () => Promise<ApiEnvelope<T>>, options: UseApiResourceOptions<T> = {}) {
  const loaderRef = useRef(loader);
  const optionsRef = useRef(options);
  const dataRef = useRef<T | null>(null);
  const inFlightRef = useRef(false);
  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [lastUpdatedAt, setLastUpdatedAt] = useState<string | null>(null);
  const setLastRequestId = useSetAtom(lastRequestIdAtom);

  useEffect(() => {
    loaderRef.current = loader;
  }, [loader]);

  useEffect(() => {
    optionsRef.current = options;
  }, [options]);

  const load = useCallback(async (mode: "normal" | "silent" = "normal") => {
    if (inFlightRef.current) {
      return;
    }
    inFlightRef.current = true;
    const silent = mode === "silent";
    if (silent) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }
    setError(null);
    try {
      const response = await loaderRef.current();
      dataRef.current = response.data;
      setData(response.data);
      setLastRequestId(response.requestId);
      setLastUpdatedAt(new Date().toISOString());
    } catch (loadError) {
      setError(loadError);
    } finally {
      inFlightRef.current = false;
      if (silent) {
        setRefreshing(false);
      } else {
        setLoading(false);
      }
    }
  }, [setLastRequestId]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    let disposed = false;
    let timer: ReturnType<typeof setTimeout> | null = null;

    const resolveInterval = () => {
      const option = optionsRef.current.pollIntervalMs;
      if (!option) {
        return false;
      }
      if (typeof document !== "undefined" && document.hidden) {
        return optionsRef.current.hiddenPollIntervalMs ?? 30000;
      }
      return typeof option === "function" ? option(dataRef.current) : option;
    };

    const schedule = () => {
      if (disposed) {
        return;
      }
      const interval = resolveInterval();
      if (!interval) {
        return;
      }
      timer = setTimeout(() => {
        void load("silent").finally(schedule);
      }, interval);
    };

    const handleVisibilityChange = () => {
      if (timer) {
        clearTimeout(timer);
        timer = null;
      }
      schedule();
    };

    schedule();
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", handleVisibilityChange);
    }

    return () => {
      disposed = true;
      if (timer) {
        clearTimeout(timer);
      }
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", handleVisibilityChange);
      }
    };
  }, [load]);

  return {
    data,
    loading,
    refreshing,
    error,
    lastUpdatedAt,
    reload: () => load(),
    refreshSilently: () => load("silent"),
  };
}
