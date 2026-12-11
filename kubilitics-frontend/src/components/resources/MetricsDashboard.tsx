import { useState, useEffect, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { motion } from 'framer-motion';
import { Cpu, HardDrive, Network, Activity, TrendingUp, TrendingDown, RefreshCw, Info, BarChart2, Download, Copy, CalendarRange } from 'lucide-react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { SectionCard } from './SectionCard';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { Tooltip as UiTooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import {
  AreaChart,
  Area,
  LineChart,
  Line,
  XAxis,
  YAxis,
  CartesianGrid,
  Tooltip,
  ResponsiveContainer,
  BarChart,
  Bar,
} from 'recharts';
import { cn } from '@/lib/utils';
import { parseK8sCpuToMillicores, parseK8sQuantityToBytes } from '@/lib/k8sQuantity';
import { formatAxisTick, formatTooltipTimestamp, getDateRangeLabel } from '@/lib/chartTime';

const TOOLTIP_CPU_UNIT = 'Processing power over time. 1000m = 1 CPU core. Spikes may indicate heavy computation or request surges.';
const TOOLTIP_MEMORY_UNIT = 'RAM allocation over time. Steady growth may indicate a memory leak. Sudden drops typically mean a pod restart.';
import { useMetricsSummary, type MetricsSummaryResourceType } from '@/hooks/useMetricsSummary';
import { useMetricsHistory } from '@/hooks/useMetricsHistory';
import { useBackendConfigStore } from '@/stores/backendConfigStore';
import { toast } from '@/components/ui/sonner';
import {
  TOOLTIP_METRICS_CPU_USAGE,
  TOOLTIP_METRICS_MEMORY_USAGE,
  TOOLTIP_METRICS_LIST_VS_DETAIL,
  TOOLTIP_METRICS_NETWORK_IO,
  TOOLTIP_POD_USAGE_SAME_AS_LIST,
  TOOLTIP_USAGE_VS_LIMITS,
} from '@/lib/k8sTooltips';
import { BackendApiError } from '@/services/backendApiClient';

import { useActiveClusterId } from '@/hooks/useActiveClusterId';
interface MetricDataPoint {
  time: string;
  /** Raw epoch seconds backing `time`'s formatted label — lets the tooltip
   *  show the full absolute date+time regardless of the axis label's format. */
  ts: number;
  value: number;
}

interface ResourceMetrics {
  cpu: MetricDataPoint[];
  memory: MetricDataPoint[];
  network: { time: string; ts: number; in: number; out: number }[];
  /** Unit the network points are expressed in (auto-scaled: B/s, KB/s, MB/s, GB/s). */
  networkUnit?: string;
}

/** Optional pod spec for computing usage vs limits (same as Containers tab). */
export interface PodResourceForMetrics {
  spec?: {
    containers?: Array<{
      name: string;
      resources?: {
        requests?: { cpu?: string; memory?: string };
        limits?: { cpu?: string; memory?: string };
      };
    }>;
  };
}

/** Resource types that use the unified metrics summary API (all except cluster). */
const METRICS_SUMMARY_TYPES: MetricsSummaryResourceType[] = [
  'pod',
  'node',
  'deployment',
  'replicaset',
  'statefulset',
  'daemonset',
  'job',
  'cronjob',
  'service',
];

function isMetricsSummaryType(t: string): t is MetricsSummaryResourceType {
  return METRICS_SUMMARY_TYPES.includes(t as MetricsSummaryResourceType);
}

/**
 * Props for MetricsDashboard. One unified metrics API for pod, node, and all workload types.
 * Data decides rendering; same UI for all. Never empty without a reason (no data because X + resolution hints).
 */
interface MetricsDashboardProps {
  resourceType: 'pod' | 'node' | 'cluster' | MetricsSummaryResourceType;
  resourceName?: string;
  namespace?: string;
  /** When provided (e.g. from PodDetail), enables "Usage vs limits" row. */
  podResource?: PodResourceForMetrics | null;
  /** Optional; for display only. Metrics use the active cluster (same as the rest of the app). */
  clusterId?: string | null;
}

// METRICS-2 (docs/PRODUCTION-RELIABILITY-AUDIT.md): previously only
// recognized the "m"/"Mi"-suffixed shape and silently returned 0 for any
// other valid Kubernetes quantity (e.g. a whole-core "1" CPU value) or
// invalid input. Delegates to the canonical parser.
function parsePodCpuValue(s: string): number {
  return parseK8sCpuToMillicores(s) ?? 0;
}

function parsePodMemoryMi(s: string): number {
  const bytes = parseK8sQuantityToBytes(s);
  return bytes == null ? 0 : bytes / (1024 * 1024);
}

/** Format CPU millicores with clean display: 0→"0m", <0.001→"< 1m", <1→2dp, <100→1dp, >=100→0dp */
function formatCpuMillicores(v: number): string {
  if (v === 0) return '0m';
  if (v < 0.001) return '< 1m';
  if (v < 1) return `${v.toFixed(2)}m`;
  if (v < 100) return `${v.toFixed(1)}m`;
  return `${Math.round(v)}m`;
}

/** Format memory MiB with clean display: 0→"0Mi", <1→2dp, <100→1dp, >=100→0dp */
function formatMemoryMi(v: number): string {
  if (v === 0) return '0Mi';
  if (v < 1) return `${v.toFixed(2)}Mi`;
  if (v < 100) return `${v.toFixed(1)}Mi`;
  return `${Math.round(v)}Mi`;
}

/** Format CPU trend delta: handles sign prefix externally */
function formatCpuDelta(v: number): string {
  const abs = Math.abs(v);
  if (abs === 0) return '0m';
  if (abs < 0.001) return '< 1m';
  if (abs < 1) return `${abs.toFixed(2)}m`;
  if (abs < 100) return `${abs.toFixed(1)}m`;
  return `${Math.round(abs)}m`;
}

/** Format memory trend delta */
function formatMemoryDelta(v: number): string {
  const abs = Math.abs(v);
  if (abs === 0) return '0Mi';
  if (abs < 1) return `${abs.toFixed(2)}Mi`;
  if (abs < 100) return `${abs.toFixed(1)}Mi`;
  return `${Math.round(abs)}Mi`;
}

// METRICS-2: the old bare-number CPU heuristic (`v < 10 ? v*1000 : v`) guessed
// "cores vs. already-millicores" from magnitude alone — ambiguous and wrong
// for e.g. a legitimate 15-core node (would have been left as 15m instead of
// 15000m). The canonical parser treats a bare number as whole cores,
// matching real Kubernetes quantity semantics unambiguously.
function parseCPUToMillicores(s: string): number {
  return parseK8sCpuToMillicores(s) ?? 0;
}

function parseMemoryToBytes(s: string): number {
  return parseK8sQuantityToBytes(s) ?? 0;
}

/**
 * Metrics tab content for Pod, Node, and all workload detail pages.
 * Single unified API (GET .../metrics/summary); data decides rendering. Never empty without a reason.
 */
/** Format bytes into human-readable string with appropriate unit */
function formatBytes(bytes: number): string {
  if (bytes === 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.floor(Math.log(Math.abs(bytes)) / Math.log(1024));
  const idx = Math.min(i, units.length - 1);
  const val = bytes / Math.pow(1024, idx);
  return `${val < 10 ? val.toFixed(2) : val < 100 ? val.toFixed(1) : val.toFixed(0)} ${units[idx]}`;
}

/**
 * Tooltip label: always the full absolute date+time, read from the raw `ts`
 * carried on the hovered point — independent of how the axis label itself is
 * formatted, so hovering never leaves the day ambiguous even on short ranges.
 */
function tooltipLabelFormatter(label: string, payload?: Array<{ payload?: { ts?: number } }>): string {
  const ts = payload?.[0]?.payload?.ts;
  return typeof ts === 'number' ? formatTooltipTimestamp(ts) : label;
}

/** Compute per-interval deltas from cumulative network values */
function computeNetworkRates(
  points: { ts: number; network_rx?: number; network_tx?: number }[],
  rangeValue: string
): { time: string; ts: number; in: number; out: number }[] {
  if (points.length < 2) return [];
  const result: { time: string; ts: number; in: number; out: number }[] = [];
  for (let i = 1; i < points.length; i++) {
    const prev = points[i - 1];
    const curr = points[i];
    const dt = curr.ts - prev.ts;
    if (dt <= 0) continue;
    const rxDelta = Math.max(0, (curr.network_rx ?? 0) - (prev.network_rx ?? 0));
    const txDelta = Math.max(0, (curr.network_tx ?? 0) - (prev.network_tx ?? 0));
    // bytes/s — scaled to a readable unit by scaleNetworkRates
    result.push({
      time: formatAxisTick(curr.ts, rangeValue),
      ts: curr.ts,
      in: rxDelta / dt,
      out: txDelta / dt,
    });
  }
  return result;
}

const RATE_UNITS = ['B/s', 'KB/s', 'MB/s', 'GB/s'] as const;

/**
 * Express every point in ONE auto-chosen unit (picked from the peak value) so
 * the chart axis, tooltip, summary and "Avg" all agree. Previously the chart
 * was hard-coded KB/s while the card above showed cumulative GB, so a busy
 * workload read as "5,000,000 KB/s" next to "1.2 GB" and users lost the metric.
 */
export function scaleNetworkRates(points: { time: string; ts: number; in: number; out: number }[]): {
  points: { time: string; ts: number; in: number; out: number }[];
  unit: string;
} {
  const peak = points.reduce((m, p) => Math.max(m, p.in, p.out), 0);
  let idx = 0;
  while (idx < RATE_UNITS.length - 1 && peak / Math.pow(1024, idx) >= 1024) idx++;
  const div = Math.pow(1024, idx);
  return { points: points.map((p) => ({ ...p, in: p.in / div, out: p.out / div })), unit: RATE_UNITS[idx] };
}

const TIME_RANGES = [
  { label: '5m', value: '5m' },
  { label: '15m', value: '15m' },
  { label: '30m', value: '30m' },
  { label: '1h', value: '1h' },
  { label: '6h', value: '6h' },
  { label: '24h', value: '24h' },
  { label: '7d', value: '168h' },
] as const;

export function MetricsDashboard({ resourceType, resourceName, namespace, podResource }: MetricsDashboardProps) {
  const [metrics, setMetrics] = useState<ResourceMetrics | null>(null);
  const [activeTab, setActiveTab] = useState('overview');
  const [timeRange, setTimeRange] = useState('15m');

  const currentClusterId = useActiveClusterId();
  const summaryType: MetricsSummaryResourceType | null = isMetricsSummaryType(resourceType) ? resourceType : null;
  const {
    data: queryResult,
    isLoading: summaryLoading,
    error: summaryError,
    refetch: refetchSummary,
  } = useMetricsSummary(summaryType ?? 'pod', namespace, resourceName, {
    enabled: !!summaryType && !!resourceName && (resourceType === 'node' || !!namespace),
  });

  const summary = queryResult?.summary;

  // Fetch history from backend (SQLite for long ranges, ring buffer for short)
  const { data: historyResult, refetch: refetchHistory } = useMetricsHistory(summaryType ?? 'pod', namespace, resourceName, {
    enabled: !!summaryType && !!resourceName && (resourceType === 'node' || !!namespace),
    duration: timeRange,
  });

  const filteredHistory = useMemo(() => historyResult?.points ?? [], [historyResult?.points]);

  const historyPointCount = filteredHistory.length;

  /** "Oct 8 – Oct 14, 2026"-style banner; null when everything's the same day. */
  const dateRangeLabel = useMemo(() => getDateRangeLabel(filteredHistory), [filteredHistory]);

  /** Chart data from real history, filtered by selected time range. */
  const resourceMetrics = useMemo<ResourceMetrics | null>(() => {
    if (!summary) return null;
    const cpuVal = parseCPUToMillicores(summary.total_cpu);
    const memVal = parseMemoryToBytes(summary.total_memory) / (1024 * 1024);

    let cpuPoints: MetricDataPoint[];
    let memPoints: MetricDataPoint[];

    if (filteredHistory.length >= 2) {
      cpuPoints = filteredHistory.map((p) => ({ time: formatAxisTick(p.ts, timeRange), ts: p.ts, value: p.cpu_milli }));
      memPoints = filteredHistory.map((p) => ({ time: formatAxisTick(p.ts, timeRange), ts: p.ts, value: p.memory_mib }));
    } else {
      const nowTs = Date.now() / 1000;
      const timeStr = formatAxisTick(nowTs, timeRange);
      cpuPoints = [{ time: timeStr, ts: nowTs, value: cpuVal }];
      memPoints = [{ time: timeStr, ts: nowTs, value: memVal }];
    }

    // Network I/O — rates from cumulative values, in one auto-scaled unit
    const scaledNet = scaleNetworkRates(computeNetworkRates(filteredHistory, timeRange));

    return { cpu: cpuPoints, memory: memPoints, network: scaledNet.points, networkUnit: scaledNet.unit };
  }, [summary, filteredHistory, timeRange]);

  useEffect(() => {
    if (resourceType === 'cluster') {
      setMetrics(null);
      return;
    }
    if (!isMetricsSummaryType(resourceType)) {
      setMetrics(null);
      return;
    }
    // Don't clear metrics while loading — keep showing previous data or let the
    // loading spinner render naturally. Clearing to null caused "Metrics unavailable"
    // to flash on every first load before data arrived.
    if (summaryLoading && !queryResult) {
      return;
    }
    if (resourceMetrics) {
      setMetrics(resourceMetrics);
    } else {
      setMetrics(null);
    }
  }, [resourceType, summaryLoading, queryResult, resourceMetrics]);

  /** Per-pod table: same shape as before (pods from summary). */
  const podsForTable = summary?.pods ?? [];

  const handleRefresh = () => { refetchSummary(); refetchHistory(); };

  // All hooks must be called unconditionally (before any early return) to satisfy Rules of Hooks.
  const usageVsLimits = useMemo<{ cpuPct: number; memPct: number } | null>(() => {
    if (resourceType !== 'pod' || !summary || !podResource?.spec?.containers?.length) return null;
    const specContainers = podResource.spec.containers;
    const podMetrics = summary.pods?.[0];
    const containerMetricsList = podMetrics?.containers ?? [];
    const podCpuMc = podMetrics?.cpu ? parseCPUToMillicores(podMetrics.cpu) : parseCPUToMillicores(summary.total_cpu);
    const podMemBytes = podMetrics?.memory ? parseMemoryToBytes(podMetrics.memory) : parseMemoryToBytes(summary.total_memory);
    const containerCount = specContainers.length;
    let totalCpuPct = 0;
    let totalMemPct = 0;
    let countWithLimits = 0;
    specContainers.forEach((c) => {
      const cm = containerMetricsList.find((m) => m.name === c.name);
      const usageCpuMc = cm ? parseCPUToMillicores(cm.cpu) : containerCount > 0 ? podCpuMc / containerCount : 0;
      const usageMemBytes = cm ? parseMemoryToBytes(cm.memory) : containerCount > 0 ? podMemBytes / containerCount : 0;
      const limitCpuMc = c.resources?.limits?.cpu ? parseCPUToMillicores(c.resources.limits.cpu) : 0;
      const limitMemBytes = c.resources?.limits?.memory ? parseMemoryToBytes(c.resources.limits.memory) : 0;
      if (limitCpuMc > 0 || limitMemBytes > 0) {
        countWithLimits++;
        totalCpuPct += limitCpuMc > 0 ? Math.min(100, (usageCpuMc / limitCpuMc) * 100) : 0;
        totalMemPct += limitMemBytes > 0 ? Math.min(100, (usageMemBytes / limitMemBytes) * 100) : 0;
      }
    });
    if (countWithLimits === 0) return null;
    return {
      cpuPct: totalCpuPct / countWithLimits,
      memPct: totalMemPct / countWithLimits,
    };
  }, [resourceType, summary, podResource]);

  const CPU_MIN_RANGE = 10;
  const MEMORY_MIN_RANGE = 20;

  const cpuDomainMax = useMemo(() => {
    if (!metrics?.cpu?.length) return CPU_MIN_RANGE;
    const values = metrics.cpu.map(d => d.value).filter(v => typeof v === 'number' && !isNaN(v) && v >= 0 && v < 100000);
    const maxVal = values.length > 0 ? Math.max(...values) : 1;
    const raw = Math.max(maxVal * 1.2, CPU_MIN_RANGE);
    // Round up to nearest nice number for clean Y-axis ticks
    if (raw <= 10) return Math.ceil(raw);
    if (raw <= 50) return Math.ceil(raw / 5) * 5;
    if (raw <= 200) return Math.ceil(raw / 10) * 10;
    return Math.ceil(raw / 50) * 50;
  }, [metrics?.cpu]);

  const memoryDomainMax = useMemo(() => {
    if (!metrics?.memory?.length) return MEMORY_MIN_RANGE;
    // Filter out bogus values (> 100Gi = 102400Mi is unrealistic for a single pod)
    const values = metrics.memory.map(d => d.value).filter(v => typeof v === 'number' && !isNaN(v) && v >= 0 && v < 102400);
    const maxVal = values.length > 0 ? Math.max(...values) : 1;
    const raw = Math.max(maxVal * 1.2, MEMORY_MIN_RANGE);
    // Round up to nearest nice number for clean Y-axis ticks
    if (raw <= 10) return Math.ceil(raw);
    if (raw <= 100) return Math.ceil(raw / 5) * 5;
    if (raw <= 1000) return Math.ceil(raw / 50) * 50;
    return Math.ceil(raw / 100) * 100;
  }, [metrics?.memory]);

  // Derived values used only when metrics is non-null; computed here so hook order is fixed.
  const currentCpu = metrics?.cpu?.[metrics.cpu.length - 1]?.value ?? 0;
  const currentMemory = metrics?.memory?.[metrics.memory.length - 1]?.value ?? 0;
  const prevCpu = metrics?.cpu?.[metrics.cpu.length - 2]?.value ?? currentCpu;
  const prevMemory = metrics?.memory?.[metrics.memory.length - 2]?.value ?? currentMemory;
  const cpuTrend = currentCpu - prevCpu;
  const memoryTrend = currentMemory - prevMemory;

  // Time delta between last two data points for helper text
  const histLen = filteredHistory.length;
  const lastTs = histLen >= 1 ? filteredHistory[histLen - 1]?.ts ?? 0 : 0;
  const prevTs = histLen >= 2 ? filteredHistory[histLen - 2]?.ts ?? 0 : 0;
  const trendTimeDeltaSec = lastTs && prevTs ? Math.round(lastTs - prevTs) : 0;
  const trendTimeLabel = trendTimeDeltaSec > 0
    ? trendTimeDeltaSec < 60 ? `vs ${trendTimeDeltaSec}s ago` : `vs ${Math.round(trendTimeDeltaSec / 60)}m ago`
    : '';
  // Network: use cumulative bytes from summary for totals, rates from chart data for avg rate
  const cumulativeRxBytes = summary?.total_network_rx ?? 0;
  const cumulativeTxBytes = summary?.total_network_tx ?? 0;
  const cumulativeRxFormatted = formatBytes(cumulativeRxBytes);
  const cumulativeTxFormatted = formatBytes(cumulativeTxBytes);
  const cumulativeTotalFormatted = formatBytes(cumulativeRxBytes + cumulativeTxBytes);
  // Average rate from chart points, in the chart's unit (metrics.networkUnit)
  const networkUnit = metrics?.networkUnit ?? 'KB/s';
  const avgRateIn = metrics?.network?.length ? metrics.network.reduce((s, d) => s + d.in, 0) / metrics.network.length : 0;
  const avgRateOut = metrics?.network?.length ? metrics.network.reduce((s, d) => s + d.out, 0) / metrics.network.length : 0;
  const podUsageCpuDisplay = formatCpuMillicores(currentCpu);
  const podUsageMemoryDisplay = formatMemoryMi(currentMemory);
  const isSingleOrFewPoints = false; // Forced false to show history by default

  // Stats computed from real history
  const cpuStats = useMemo(() => {
    const vals = (metrics?.cpu ?? []).map(d => d.value).filter(v => typeof v === 'number' && !isNaN(v) && v >= 0);
    if (vals.length === 0) return null;
    const min = Math.min(...vals);
    const max = Math.max(...vals);
    const avg = vals.reduce((a, b) => a + b, 0) / vals.length;
    return { min, max, avg };
  }, [metrics?.cpu]);

  const memStats = useMemo(() => {
    const vals = (metrics?.memory ?? []).map(d => d.value).filter(v => typeof v === 'number' && !isNaN(v) && v >= 0);
    if (vals.length === 0) return null;
    const min = Math.min(...vals);
    const max = Math.max(...vals);
    const avg = vals.reduce((a, b) => a + b, 0) / vals.length;
    return { min, max, avg };
  }, [metrics?.memory]);

  const isLoading = !!summaryType && summaryLoading && !queryResult;
  const needsConnect = !currentClusterId && !!summaryType;
  const isClusterNotFound =
    queryResult?.error_code === 'CLUSTER_NOT_FOUND' ||
    (summaryError instanceof BackendApiError && summaryError.status === 404);
  const noDataReason = queryResult?.error;

  if (isLoading) {
    return (
      <div className="flex items-center justify-center h-64">
        <div className="animate-spin rounded-full h-8 w-8 border-b-2 border-primary" />
      </div>
    );
  }

  if (!metrics) {
    const metricsServerMissing = !needsConnect && !isClusterNotFound && !noDataReason && resourceType !== 'cluster';
    return (
      <div className="flex flex-col items-center justify-center h-64 text-center text-muted-foreground">
        <Activity className="h-12 w-12 mb-3 opacity-50" />
        <p className="font-medium text-foreground">Metrics unavailable</p>
        <p className="text-sm mt-1 max-w-sm">
          {needsConnect
            ? 'Select a cluster in the header dropdown or connect via Connect so metrics can load. Metrics use the cluster you selected there.'
            : isClusterNotFound
              ? 'Cluster not found in backend. Add this cluster via Connect (or Settings) to view metrics.'
              : noDataReason
                ? `No data because ${noDataReason}`
                : resourceType === 'cluster'
                  ? 'Metrics are not available for cluster scope yet.'
                  : 'Metrics Server is not installed on this cluster. Install it to view real-time CPU and memory usage.'}
        </p>
        {noDataReason && (
          <p className="text-xs mt-2 max-w-sm text-muted-foreground">
            Resolution: ensure the cluster is connected, metrics-server is installed, and the resource has running pods.
          </p>
        )}
        {metricsServerMissing && (
          <div className="mt-3 max-w-lg mx-auto p-3 rounded-lg bg-muted/30 border border-border/50">
            <p className="text-xs font-medium text-foreground mb-2">Quick Install — run in your terminal:</p>
            <div className="flex items-center gap-2 p-2 rounded-md bg-slate-900 text-slate-100 font-mono text-xs">
              <code className="flex-1 select-all">helm repo add metrics-server https://kubernetes-sigs.github.io/metrics-server/ && helm install metrics-server metrics-server/metrics-server -n kube-system</code>
              <button
                className="text-muted-foreground hover:text-white shrink-0"
                onClick={() => {
                  navigator.clipboard.writeText('helm repo add metrics-server https://kubernetes-sigs.github.io/metrics-server/ && helm install metrics-server metrics-server/metrics-server -n kube-system');
                  toast.success('Command copied — paste in Shell to install');
                }}
              >
                <Copy className="h-3.5 w-3.5" />
              </button>
            </div>
            <p className="text-[10px] text-muted-foreground mt-1.5">Or use the Shell tab above. Metrics appear within 60 seconds after install.</p>
          </div>
        )}
        <div className="flex items-center gap-2 mt-3">
          {summaryType && (
            <Button variant="outline" size="sm" onClick={handleRefresh}>
              <RefreshCw className="h-4 w-4 mr-2" />
              Retry
            </Button>
          )}
        </div>
      </div>
    );
  }

  return (
    <SectionCard
      icon={BarChart2}
      title="Metrics"
      tooltip={
        <>
          <p className="font-medium">Metrics</p>
          <p className="mt-1 text-muted-foreground text-xs">
            Real-time performance data for {resourceName || resourceType}
            {namespace && ` in ${namespace}`}
          </p>
          <p className="mt-2 text-muted-foreground text-xs border-t border-border/40 pt-2">
            {TOOLTIP_METRICS_LIST_VS_DETAIL}
          </p>
        </>
      }
    >
      <motion.div
        initial={{ opacity: 0 }}
        animate={{ opacity: 1 }}
        className="space-y-6"
      >
        {/* 1. Resource Allocation — Usage vs Requests vs Limits (most critical: "am I near my limits?") */}
        {usageVsLimits != null && (
          <div>
            <UiTooltip>
              <TooltipTrigger asChild>
                <h3 className="text-sm font-semibold text-foreground mb-3 flex items-center gap-2 cursor-help">
                  <Activity className="h-4 w-4 text-primary" />
                  Resource Allocation
                </h3>
              </TooltipTrigger>
              <TooltipContent side="top" className="max-w-xs">{TOOLTIP_USAGE_VS_LIMITS}</TooltipContent>
            </UiTooltip>

            {/* Allocation bars with progress */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden">
                <CardContent className="p-4 space-y-3">
                  <div className="flex items-center gap-3">
                    <div className="p-2 rounded-lg bg-blue-500/10">
                      <Cpu className="h-5 w-5 text-blue-500" />
                    </div>
                    <div className="flex-1">
                      <div className="flex items-center justify-between mb-1">
                        <p className="text-sm text-muted-foreground">CPU of limit</p>
                        <p className="text-sm font-bold tabular-nums">{usageVsLimits.cpuPct.toFixed(1)}%</p>
                      </div>
                      <div className="h-2 w-full rounded-full bg-muted/50 overflow-hidden">
                        <div
                          className={cn(
                            'h-full rounded-full transition-all duration-700',
                            usageVsLimits.cpuPct < 60 ? 'bg-emerald-500' : usageVsLimits.cpuPct < 80 ? 'bg-amber-500' : 'bg-red-500'
                          )}
                          style={{ width: `${Math.min(usageVsLimits.cpuPct, 100)}%` }}
                        />
                      </div>
                    </div>
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {podUsageCpuDisplay} used
                    {usageVsLimits.cpuPct < 20 ? ' · Well under limit' : usageVsLimits.cpuPct > 80 ? ' · Throttling risk' : ''}
                  </p>
                </CardContent>
              </Card>
              <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden">
                <CardContent className="p-4 space-y-3">
                  <div className="flex items-center gap-3">
                    <div className="p-2 rounded-lg bg-purple-500/10">
                      <HardDrive className="h-5 w-5 text-purple-500" />
                    </div>
                    <div className="flex-1">
                      <div className="flex items-center justify-between mb-1">
                        <p className="text-sm text-muted-foreground">Memory of limit</p>
                        <p className="text-sm font-bold tabular-nums">{usageVsLimits.memPct.toFixed(1)}%</p>
                      </div>
                      <div className="h-2 w-full rounded-full bg-muted/50 overflow-hidden">
                        <div
                          className={cn(
                            'h-full rounded-full transition-all duration-700',
                            usageVsLimits.memPct < 60 ? 'bg-emerald-500' : usageVsLimits.memPct < 80 ? 'bg-amber-500' : 'bg-red-500'
                          )}
                          style={{ width: `${Math.min(usageVsLimits.memPct, 100)}%` }}
                        />
                      </div>
                    </div>
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {podUsageMemoryDisplay} used
                    {usageVsLimits.memPct < 20 ? ' · Well under limit' : usageVsLimits.memPct > 80 ? ' · OOM risk' : ''}
                  </p>
                </CardContent>
              </Card>
            </div>
          </div>
        )}

        {/* 2. Current usage cards (what's happening now) */}
        <div>
          <UiTooltip>
            <TooltipTrigger asChild>
              <h3 className="text-sm font-semibold text-foreground mb-3 flex items-center gap-2 cursor-help">
                {resourceType === 'node' ? 'Node usage' : resourceType !== 'pod' ? 'Usage (aggregated from pods)' : 'Current usage'}
              </h3>
            </TooltipTrigger>
            <TooltipContent side="top" className="max-w-xs">{TOOLTIP_POD_USAGE_SAME_AS_LIST}</TooltipContent>
          </UiTooltip>
          <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
            <UiTooltip>
              <TooltipTrigger asChild>
                <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden cursor-help">
                  <CardContent className="p-4">
                    <div className="flex items-center justify-between">
                      <div className="flex items-center gap-3">
                        <div className="p-2 rounded-lg bg-blue-500/10">
                          <Cpu className="h-5 w-5 text-blue-500" />
                        </div>
                        <div>
                          <p className="text-sm text-muted-foreground">CPU</p>
                          <p className="text-2xl font-semibold tabular-nums">{podUsageCpuDisplay}</p>
                        </div>
                      </div>
                      {metrics.cpu.length >= 2 && (
                        <div className="flex flex-col items-end">
                          <div className={cn(
                            'flex items-center gap-1 text-sm',
                            cpuTrend >= 0 ? 'text-error' : 'text-success'
                          )}>
                            {cpuTrend >= 0 ? <TrendingUp className="h-4 w-4" /> : <TrendingDown className="h-4 w-4" />}
                            {cpuTrend >= 0 ? '+' : '-'}{formatCpuDelta(cpuTrend)}
                          </div>
                          {trendTimeLabel && <span className="text-[11px] text-muted-foreground font-medium">{trendTimeLabel}</span>}
                        </div>
                      )}
                    </div>
                  </CardContent>
                </Card>
              </TooltipTrigger>
              <TooltipContent side="top" className="max-w-xs">{TOOLTIP_METRICS_CPU_USAGE}</TooltipContent>
            </UiTooltip>

            <UiTooltip>
              <TooltipTrigger asChild>
                <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden cursor-help">
                  <CardContent className="p-4">
                    <div className="flex items-center justify-between">
                      <div className="flex items-center gap-3">
                        <div className="p-2 rounded-lg bg-purple-500/10">
                          <HardDrive className="h-5 w-5 text-purple-500" />
                        </div>
                        <div>
                          <p className="text-sm text-muted-foreground">Memory</p>
                          <p className="text-2xl font-semibold tabular-nums">{podUsageMemoryDisplay}</p>
                        </div>
                      </div>
                      {metrics.memory.length >= 2 && (
                        <div className="flex flex-col items-end">
                          <div className={cn(
                            'flex items-center gap-1 text-sm',
                            memoryTrend >= 0 ? 'text-error' : 'text-success'
                          )}>
                            {memoryTrend >= 0 ? <TrendingUp className="h-4 w-4" /> : <TrendingDown className="h-4 w-4" />}
                            {memoryTrend >= 0 ? '+' : '-'}{formatMemoryDelta(memoryTrend)}
                          </div>
                          {trendTimeLabel && <span className="text-[11px] text-muted-foreground font-medium">{trendTimeLabel}</span>}
                        </div>
                      )}
                    </div>
                  </CardContent>
                </Card>
              </TooltipTrigger>
              <TooltipContent side="top" className="max-w-xs">{TOOLTIP_METRICS_MEMORY_USAGE}</TooltipContent>
            </UiTooltip>

            <UiTooltip>
              <TooltipTrigger asChild>
                <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden cursor-help">
                  <CardContent className="p-4">
                    <div className="flex items-center justify-between">
                      <div className="flex items-center gap-3">
                        <div className="p-2 rounded-lg bg-green-500/10">
                          <Network className="h-5 w-5 text-green-500" />
                        </div>
                        <div>
                          <p className="text-sm text-muted-foreground">Network I/O (total transferred)</p>
                          <p className="text-2xl font-semibold tabular-nums">{cumulativeTotalFormatted}</p>
                        </div>
                      </div>
                      <div className="text-sm text-muted-foreground">
                        ↓{cumulativeRxFormatted} ↑{cumulativeTxFormatted}
                      </div>
                    </div>
                  </CardContent>
                </Card>
              </TooltipTrigger>
              <TooltipContent side="top" className="max-w-xs">{TOOLTIP_METRICS_NETWORK_IO}</TooltipContent>
            </UiTooltip>
          </div>
        </div>

        {/* 3. Charts with integrated time range selector (historical trends) */}
        <Tabs value={activeTab} onValueChange={setActiveTab} className="w-full">
          <div className="flex items-center justify-between gap-3 mb-3">
            {/* Chart type tabs */}
            <TabsList className="bg-slate-100 dark:bg-slate-800 p-1 border border-slate-200 dark:border-slate-700 shadow-sm h-9">
              <TabsTrigger value="overview" className="px-4 py-1.5 data-[state=active]:bg-white dark:data-[state=active]:bg-slate-700 data-[state=active]:shadow-sm data-[state=active]:text-primary data-[state=active]:border data-[state=active]:border-slate-200 dark:data-[state=active]:border-slate-600 transition-all font-semibold text-xs">Overview</TabsTrigger>
              <TabsTrigger value="cpu" className="px-4 py-1.5 data-[state=active]:bg-white dark:data-[state=active]:bg-slate-700 data-[state=active]:shadow-sm data-[state=active]:text-primary data-[state=active]:border data-[state=active]:border-slate-200 dark:data-[state=active]:border-slate-600 transition-all font-semibold text-xs">CPU</TabsTrigger>
              <TabsTrigger value="memory" className="px-4 py-1.5 data-[state=active]:bg-white dark:data-[state=active]:bg-slate-700 data-[state=active]:shadow-sm data-[state=active]:text-primary data-[state=active]:border data-[state=active]:border-slate-200 dark:data-[state=active]:border-slate-600 transition-all font-semibold text-xs">Memory</TabsTrigger>
              <TabsTrigger value="network" className="px-4 py-1.5 data-[state=active]:bg-white dark:data-[state=active]:bg-slate-700 data-[state=active]:shadow-sm data-[state=active]:text-primary data-[state=active]:border data-[state=active]:border-slate-200 dark:data-[state=active]:border-slate-600 transition-all font-semibold text-xs">Network</TabsTrigger>
            </TabsList>

            {/* Time range + controls — right-aligned, same row */}
            <div className="flex items-center gap-2">
              {dateRangeLabel && (
                <Badge variant="outline" className="gap-1 text-[10px] h-7 font-medium text-foreground">
                  <CalendarRange className="h-3 w-3" />
                  {dateRangeLabel}
                </Badge>
              )}
              <div className="flex items-center gap-0.5 bg-slate-100 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 rounded-lg p-0.5">
                {TIME_RANGES.map((r) => (
                  <button
                    key={r.value}
                    onClick={() => setTimeRange(r.value)}
                    className={cn(
                      'px-2 py-1 text-xs font-medium rounded-md transition-all duration-150',
                      timeRange === r.value
                        ? 'bg-primary text-primary-foreground shadow-sm'
                        : 'text-muted-foreground hover:text-foreground hover:bg-muted/50'
                    )}
                  >
                    {r.label}
                  </button>
                ))}
              </div>
              <Badge variant="outline" className="gap-1 tabular-nums text-[10px] h-7">
                <Activity className="h-3 w-3" />
                {historyPointCount > 0 ? `${historyPointCount} pts` : '...'}
              </Badge>
              <Button variant="outline" size="sm" onClick={handleRefresh} className="gap-1 h-7 text-xs">
                <RefreshCw className="h-3 w-3" />
                Refresh
              </Button>
            </div>
          </div>

          <TabsContent value="overview" className="mt-4">
            <div className="grid grid-cols-1 lg:grid-cols-3 gap-6">
              <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden">
                <CardHeader className="pb-2">
                  <div className="flex items-center gap-2">
                    <CardTitle className="text-base">CPU Usage Over Time</CardTitle>
                    <UiTooltip>
                      <TooltipTrigger asChild>
                        <span className="cursor-help text-muted-foreground hover:text-foreground">
                          <Info className="h-4 w-4" />
                        </span>
                      </TooltipTrigger>
                      <TooltipContent side="top" className="max-w-xs">
                        {TOOLTIP_CPU_UNIT}
                      </TooltipContent>
                    </UiTooltip>
                  </div>
                  <CardDescription>Processing power consumption over time.</CardDescription>
                </CardHeader>
                <CardContent>
                  {isSingleOrFewPoints && (
                    <p className="text-sm font-semibold text-foreground mb-2 tabular-nums">
                      Current value: {podUsageCpuDisplay}
                    </p>
                  )}
                  {isSingleOrFewPoints && (
                    <p className="text-xs text-muted-foreground mb-3">
                      Live value; more history will appear as data is collected.
                    </p>
                  )}
                  <div className="h-64 mt-4 -ml-4">
                    <ResponsiveContainer width="100%" height="100%">
                      <AreaChart data={metrics.cpu}>
                        <defs>
                          <linearGradient id="cpuGradient" x1="0" y1="0" x2="0" y2="1">
                            <stop offset="5%" stopColor="hsl(var(--primary))" stopOpacity={0.15} />
                            <stop offset="95%" stopColor="hsl(var(--primary))" stopOpacity={0} />
                          </linearGradient>
                        </defs>
                        <CartesianGrid vertical={false} strokeDasharray="0" stroke="hsl(var(--border)/0.3)" />
                        <XAxis
                          dataKey="time"
                          stroke="hsl(var(--foreground))"
                          fontSize={10}
                          axisLine={false}
                          tickLine={false}
                          interval="preserveStartEnd"
                          tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 500 }}
                        />
                        <YAxis
                          stroke="hsl(var(--foreground))"
                          fontSize={10}
                          domain={[0, cpuDomainMax]}
                          axisLine={false}
                          tickLine={false}
                          tickFormatter={(v) => (Number.isFinite(v) ? `${v}m` : '')}
                          tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 500 }}
                        />
                        <Tooltip
                          contentStyle={{
                            backgroundColor: 'var(--chart-tooltip-bg)',
                            backdropFilter: 'blur(4px)',
                            border: '1px solid hsl(var(--border))',
                            borderRadius: '8px',
                            boxShadow: '0 4px 12px rgba(0,0,0,0.05)',
                            fontSize: '11px'
                          }}
                          labelFormatter={tooltipLabelFormatter}
                          itemStyle={{ color: 'hsl(var(--primary))', fontWeight: 'bold' }}
                          formatter={(value: number) => [`${formatCpuMillicores(value)}`, 'CPU Usage']}
                        />
                        <Area
                          type="monotone"
                          dataKey="value"
                          stroke="hsl(var(--primary))"
                          fill="url(#cpuGradient)"
                          strokeWidth={1.5}
                          animationDuration={1500}
                        />
                      </AreaChart>
                    </ResponsiveContainer>
                  </div>
                </CardContent>
              </Card>

              <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden bg-white/40 dark:bg-slate-900/40 backdrop-blur-[2px]">
                <CardHeader className="pb-2">
                  <div className="flex items-center gap-2">
                    <CardTitle className="text-sm font-bold tracking-tight">Memory Utilization</CardTitle>
                    <UiTooltip>
                      <TooltipTrigger asChild>
                        <span className="cursor-help text-muted-foreground/60 hover:text-foreground">
                          <Info className="h-4 w-4" />
                        </span>
                      </TooltipTrigger>
                      <TooltipContent side="top" className="max-w-xs">{TOOLTIP_MEMORY_UNIT}</TooltipContent>
                    </UiTooltip>
                  </div>
                </CardHeader>
                <CardContent>
                  <div className="h-64 mt-4 -ml-4">
                    <ResponsiveContainer width="100%" height="100%">
                      <AreaChart data={metrics.memory}>
                        <defs>
                          <linearGradient id="memoryGradient" x1="0" y1="0" x2="0" y2="1">
                            <stop offset="5%" stopColor="hsl(270, 70%, 60%)" stopOpacity={0.15} />
                            <stop offset="95%" stopColor="hsl(270, 70%, 60%)" stopOpacity={0} />
                          </linearGradient>
                        </defs>
                        <CartesianGrid vertical={false} strokeDasharray="0" stroke="hsl(var(--border)/0.3)" />
                        <XAxis
                          dataKey="time"
                          stroke="hsl(var(--foreground))"
                          fontSize={10}
                          axisLine={false}
                          tickLine={false}
                          interval="preserveStartEnd"
                          tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }}
                        />
                        <YAxis
                          stroke="hsl(var(--foreground))"
                          fontSize={10}
                          domain={[0, memoryDomainMax]}
                          axisLine={false}
                          tickLine={false}
                          tickFormatter={(v) => (Number.isFinite(v) ? `${Math.round(v)}Mi` : '')}
                          tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }}
                        />
                        <Tooltip
                          contentStyle={{
                            backgroundColor: 'var(--chart-tooltip-bg)',
                            backdropFilter: 'blur(4px)',
                            border: '1px solid hsl(var(--border))',
                            borderRadius: '8px',
                            boxShadow: '0 4px 12px rgba(0,0,0,0.05)',
                            fontSize: '11px'
                          }}
                          labelFormatter={tooltipLabelFormatter}
                          itemStyle={{ color: 'hsl(270, 70%, 60%)', fontWeight: 'bold' }}
                          formatter={(value: number) => [`${formatMemoryMi(value)}`, 'Memory Usage']}
                        />
                        <Area
                          type="monotone"
                          dataKey="value"
                          stroke="hsl(270, 70%, 60%)"
                          fill="url(#memoryGradient)"
                          strokeWidth={1.5}
                          animationDuration={1500}
                        />
                      </AreaChart>
                    </ResponsiveContainer>
                  </div>
                </CardContent>
              </Card>

              {/* Network I/O Chart */}
              <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden">
                <CardHeader className="pb-2">
                  <CardTitle className="text-base">Network I/O</CardTitle>
                  <CardDescription>Inbound / outbound throughput ({networkUnit})</CardDescription>
                </CardHeader>
                <CardContent>
                  {metrics.network.length === 0 ? (
                    <p className="text-xs text-muted-foreground">Network data collecting...</p>
                  ) : (
                    <div className="h-64 mt-4 -ml-4">
                      <ResponsiveContainer width="100%" height="100%">
                        <BarChart data={metrics.network}>
                          <CartesianGrid vertical={false} strokeDasharray="0" stroke="hsl(var(--border)/0.3)" />
                          <XAxis dataKey="time" stroke="hsl(var(--foreground))" fontSize={10} axisLine={false} tickLine={false} interval="preserveStartEnd" tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }} />
                          <YAxis stroke="hsl(var(--foreground))" fontSize={10} axisLine={false} tickLine={false} tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }} />
                          <Tooltip contentStyle={{ backgroundColor: 'hsl(var(--popover))', border: '1px solid hsl(var(--border))', borderRadius: '8px' }} labelFormatter={tooltipLabelFormatter} />
                          <Bar dataKey="in" name="Inbound" fill="hsl(142, 70%, 45%)" radius={[4, 4, 0, 0]} />
                          <Bar dataKey="out" name="Outbound" fill="hsl(200, 70%, 50%)" radius={[4, 4, 0, 0]} />
                        </BarChart>
                      </ResponsiveContainer>
                    </div>
                  )}
                </CardContent>
              </Card>
            </div>
            {/* Quick Stats below overview charts */}
            {(cpuStats || memStats) && (
              <div className="grid grid-cols-3 gap-6 mt-4">
                {cpuStats && (
                  <div className="flex items-center gap-4 text-xs text-muted-foreground">
                    <Cpu className="h-3.5 w-3.5 text-blue-500 shrink-0" />
                    <span>Min <strong className="text-foreground">{formatCpuMillicores(cpuStats.min)}</strong></span>
                    <span>Max <strong className="text-foreground">{formatCpuMillicores(cpuStats.max)}</strong></span>
                    <span>Avg <strong className="text-foreground">{formatCpuMillicores(cpuStats.avg)}</strong></span>
                  </div>
                )}
                {memStats && (
                  <div className="flex items-center gap-4 text-xs text-muted-foreground">
                    <HardDrive className="h-3.5 w-3.5 text-purple-500 shrink-0" />
                    <span>Min <strong className="text-foreground">{formatMemoryMi(memStats.min)}</strong></span>
                    <span>Max <strong className="text-foreground">{formatMemoryMi(memStats.max)}</strong></span>
                    <span>Avg <strong className="text-foreground">{formatMemoryMi(memStats.avg)}</strong></span>
                  </div>
                )}
                {metrics.network.length > 0 && (
                  <div className="flex items-center gap-4 text-xs text-muted-foreground">
                    <Network className="h-3.5 w-3.5 text-emerald-500 shrink-0" />
                    <span>Rx <strong className="text-foreground">↓{cumulativeRxFormatted}</strong></span>
                    <span>Tx <strong className="text-foreground">↑{cumulativeTxFormatted}</strong></span>
                    <span>Avg <strong className="text-foreground">{(avgRateIn + avgRateOut).toFixed(1)} {networkUnit}</strong></span>
                  </div>
                )}
              </div>
            )}
          </TabsContent>

          <TabsContent value="cpu" className="mt-4">
            <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden">
              <CardHeader className="pb-2">
                <div className="flex items-center gap-2">
                  <CardTitle className="text-base">CPU Utilization</CardTitle>
                  <UiTooltip>
                    <TooltipTrigger asChild>
                      <span className="cursor-help text-muted-foreground hover:text-foreground">
                        <Info className="h-4 w-4" />
                      </span>
                    </TooltipTrigger>
                    <TooltipContent side="top" className="max-w-xs">
                      {TOOLTIP_CPU_UNIT}
                    </TooltipContent>
                  </UiTooltip>
                </div>
                <CardDescription>Processing power consumption over time.</CardDescription>
              </CardHeader>
              <CardContent>
                <div className="h-80 mt-4 -ml-4">
                  <ResponsiveContainer width="100%" height="100%">
                    <LineChart data={metrics.cpu}>
                      <CartesianGrid vertical={false} strokeDasharray="0" stroke="hsl(var(--border)/0.3)" />
                      <XAxis
                        dataKey="time"
                        stroke="hsl(var(--foreground))"
                        fontSize={11}
                        axisLine={false}
                        tickLine={false}
                        interval="preserveStartEnd"
                        tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }}
                      />
                      <YAxis
                        stroke="hsl(var(--foreground))"
                        fontSize={11}
                        domain={[0, cpuDomainMax]}
                        axisLine={false}
                        tickLine={false}
                        tickFormatter={(v) => (Number.isFinite(v) ? `${v}m` : '')}
                        tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }}
                      />
                      <Tooltip
                        contentStyle={{
                          backgroundColor: 'var(--chart-tooltip-bg)',
                          backdropFilter: 'blur(4px)',
                          border: '1px solid hsl(var(--border))',
                          borderRadius: '8px',
                          fontSize: '11px'
                        }}
                          labelFormatter={tooltipLabelFormatter}
                        formatter={(value: number) => [`${formatCpuMillicores(value)}`, 'CPU Usage']}
                      />
                      <Line
                        type="monotone"
                        dataKey="value"
                        stroke="hsl(var(--primary))"
                        strokeWidth={2}
                        dot={false}
                        activeDot={{ r: 4, fill: 'hsl(var(--primary))', strokeWidth: 0 }}
                        animationDuration={1500}
                      />
                    </LineChart>
                  </ResponsiveContainer>
                </div>
              </CardContent>
            </Card>
            {cpuStats && (
              <div className="grid grid-cols-3 gap-3 mt-3">
                <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                  <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Min</p>
                  <p className="text-lg font-bold tabular-nums text-foreground">{formatCpuMillicores(cpuStats.min)}</p>
                </div>
                <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                  <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Max</p>
                  <p className="text-lg font-bold tabular-nums text-foreground">{formatCpuMillicores(cpuStats.max)}</p>
                </div>
                <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                  <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Avg</p>
                  <p className="text-lg font-bold tabular-nums text-foreground">{formatCpuMillicores(cpuStats.avg)}</p>
                </div>
              </div>
            )}
          </TabsContent>

          <TabsContent value="memory" className="mt-4">
            <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden">
              <CardHeader className="pb-2">
                <div className="flex items-center gap-2">
                  <CardTitle className="text-base">Memory Utilization</CardTitle>
                  <UiTooltip>
                    <TooltipTrigger asChild>
                      <span className="cursor-help text-muted-foreground hover:text-foreground">
                        <Info className="h-4 w-4" />
                      </span>
                    </TooltipTrigger>
                    <TooltipContent side="top" className="max-w-xs">
                      {TOOLTIP_MEMORY_UNIT}
                    </TooltipContent>
                  </UiTooltip>
                </div>
                <CardDescription>RAM allocation over time. Steady growth may indicate a leak.</CardDescription>
              </CardHeader>
              <CardContent>
                <div className="h-80 mt-4 -ml-4">
                  <ResponsiveContainer width="100%" height="100%">
                    <LineChart data={metrics.memory}>
                      <CartesianGrid vertical={false} strokeDasharray="0" stroke="hsl(var(--border)/0.3)" />
                      <XAxis
                        dataKey="time"
                        stroke="hsl(var(--foreground))"
                        fontSize={11}
                        axisLine={false}
                        tickLine={false}
                        interval="preserveStartEnd"
                        tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }}
                      />
                      <YAxis
                        stroke="hsl(var(--foreground))"
                        fontSize={11}
                        domain={[0, memoryDomainMax]}
                        axisLine={false}
                        tickLine={false}
                        tickFormatter={(v) => (Number.isFinite(v) ? `${Math.round(v)}Mi` : '')}
                        tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }}
                      />
                      <Tooltip
                        contentStyle={{
                          backgroundColor: 'var(--chart-tooltip-bg)',
                          backdropFilter: 'blur(4px)',
                          border: '1px solid hsl(var(--border))',
                          borderRadius: '8px',
                          fontSize: '11px'
                        }}
                          labelFormatter={tooltipLabelFormatter}
                        formatter={(value: number) => [`${formatMemoryMi(value)}`, 'Memory Usage']}
                      />
                      <Line
                        type="monotone"
                        dataKey="value"
                        stroke="hsl(270, 70%, 60%)"
                        strokeWidth={2}
                        dot={false}
                        activeDot={{ r: 4, fill: 'hsl(270, 70%, 60%)', strokeWidth: 0 }}
                        animationDuration={1500}
                      />
                    </LineChart>
                  </ResponsiveContainer>
                </div>
              </CardContent>
            </Card>
            {memStats && (
              <div className="grid grid-cols-3 gap-3 mt-3">
                <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                  <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Min</p>
                  <p className="text-lg font-bold tabular-nums text-foreground">{formatMemoryMi(memStats.min)}</p>
                </div>
                <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                  <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Max</p>
                  <p className="text-lg font-bold tabular-nums text-foreground">{formatMemoryMi(memStats.max)}</p>
                </div>
                <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                  <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Avg</p>
                  <p className="text-lg font-bold tabular-nums text-foreground">{formatMemoryMi(memStats.avg)}</p>
                </div>
              </div>
            )}
          </TabsContent>

          <TabsContent value="network" className="mt-4">
            {/* Network Summary Cards */}
            <div className="grid grid-cols-4 gap-3 mb-4">
              <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Total Received</p>
                <p className="text-lg font-bold tabular-nums text-emerald-500">↓ {cumulativeRxFormatted}</p>
              </div>
              <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Total Sent</p>
                <p className="text-lg font-bold tabular-nums text-blue-500">↑ {cumulativeTxFormatted}</p>
              </div>
              <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Avg Rate</p>
                <p className="text-lg font-bold tabular-nums text-foreground">{(avgRateIn + avgRateOut).toFixed(1)} {networkUnit}</p>
              </div>
              <div className="rounded-lg border border-border/40 bg-card/50 p-3 text-center">
                <p className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Direction</p>
                <p className="text-sm font-medium text-muted-foreground mt-1">
                  {cumulativeRxBytes > cumulativeTxBytes * 2 ? 'Mostly inbound' : cumulativeTxBytes > cumulativeRxBytes * 2 ? 'Mostly outbound' : 'Balanced'}
                </p>
              </div>
            </div>

            <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden">
              <CardHeader className="pb-2">
                <CardTitle className="text-base">Network Throughput ({networkUnit})</CardTitle>
                <CardDescription>Transfer rate over time. Spikes may indicate backups, deployments, or attacks.</CardDescription>
              </CardHeader>
              <CardContent>
                {metrics.network.length === 0 && (
                  <p className="text-xs text-muted-foreground mb-3">
                    Network data collecting. Charts will appear as history accumulates.
                  </p>
                )}
                <div className="h-80">
                  <ResponsiveContainer width="100%" height="100%">
                    <BarChart data={metrics.network}>
                      <CartesianGrid vertical={false} strokeDasharray="0" stroke="hsl(var(--border)/0.3)" />
                      <XAxis
                        dataKey="time"
                        stroke="hsl(var(--foreground))"
                        fontSize={11}
                        axisLine={false}
                        tickLine={false}
                        tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }}
                      />
                      <YAxis
                        stroke="hsl(var(--foreground))"
                        fontSize={11}
                        axisLine={false}
                        tickLine={false}
                        tick={{ fill: 'hsl(var(--foreground))', fontSize: 10, fontWeight: 600 }}
                      />
                      <Tooltip
                        contentStyle={{
                          backgroundColor: 'hsl(var(--popover))',
                          border: '1px solid hsl(var(--border))',
                          borderRadius: '8px',
                        }}
                          labelFormatter={tooltipLabelFormatter}
                      />
                      <Bar dataKey="in" name="Inbound" fill="hsl(142, 70%, 45%)" radius={[4, 4, 0, 0]} />
                      <Bar dataKey="out" name="Outbound" fill="hsl(200, 70%, 50%)" radius={[4, 4, 0, 0]} />
                    </BarChart>
                  </ResponsiveContainer>
                </div>
              </CardContent>
            </Card>
          </TabsContent>
        </Tabs>

        {/* 4. Per-pod breakdown — only for controllers with 2+ replicas */}
        {podsForTable.length > 1 ? (
          <div>
            <h3 className="text-sm font-semibold text-foreground mb-2">Per-pod</h3>
            <div className="rounded-lg border border-border/50 overflow-hidden">
              <div className="grid grid-cols-4 gap-2 p-3 bg-muted/40 text-xs font-medium text-muted-foreground">
                <span>Pod</span>
                <span>CPU</span>
                <span>Memory</span>
                <span>Network I/O</span>
              </div>
              {podsForTable.map((p) => {
                const rx = (p.network_rx_bytes ?? 0) / (1024 * 1024);
                const tx = (p.network_tx_bytes ?? 0) / (1024 * 1024);
                return (
                  <div
                    key={p.name}
                    className="grid grid-cols-4 gap-2 p-3 border-t border-border/50 text-sm"
                  >
                    <span className="font-medium truncate" title={p.name}>{p.name}</span>
                    <span className="tabular-nums">{p.cpu || '-'}</span>
                    <span className="tabular-nums">{p.memory || '-'}</span>
                    <span className="tabular-nums text-xs">
                      {rx > 0 || tx > 0 ? `↓${rx.toFixed(1)}Mi ↑${tx.toFixed(1)}Mi` : '-'}
                    </span>
                  </div>
                );
              })}
            </div>
          </div>
        ) : null}

        {/* 5. Resources by Container table (config reference, least critical) */}
        {usageVsLimits != null && podResource?.spec?.containers && podResource.spec.containers.length > 0 && (
          <Card className="rounded-xl border border-border/50 shadow-sm overflow-hidden">
            <CardHeader className="pb-2">
              <CardTitle className="text-sm">Resources by Container</CardTitle>
              <CardDescription>CPU and memory requests and limits configured per container.</CardDescription>
            </CardHeader>
            <CardContent className="p-0">
              <div className="overflow-x-auto">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-border/50 bg-muted/30">
                      <th className="text-left p-3 font-medium text-muted-foreground">Container</th>
                      <th className="text-right p-3 font-medium text-blue-500">CPU Request</th>
                      <th className="text-right p-3 font-medium text-blue-600">CPU Limit</th>
                      <th className="text-right p-3 font-medium text-purple-500">Memory Request</th>
                      <th className="text-right p-3 font-medium text-purple-600">Memory Limit</th>
                    </tr>
                  </thead>
                  <tbody>
                    {podResource.spec.containers.map((c) => (
                      <tr key={c.name} className="border-b border-border/30 last:border-0">
                        <td className="p-3 font-medium">{c.name}</td>
                        <td className="p-3 text-right tabular-nums">{c.resources?.requests?.cpu ?? '—'}</td>
                        <td className="p-3 text-right tabular-nums">{c.resources?.limits?.cpu ?? '—'}</td>
                        <td className="p-3 text-right tabular-nums">{c.resources?.requests?.memory ?? '—'}</td>
                        <td className="p-3 text-right tabular-nums">{c.resources?.limits?.memory ?? '—'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </CardContent>
          </Card>
        )}
      </motion.div>
    </SectionCard>
  );
}
