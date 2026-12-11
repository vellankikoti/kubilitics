/**
 * Cluster Capacity — Three Recharts donut gauges (Pods, CPU, Memory)
 * plus layered capacity bars. Matches ClusterHealthWidget visual language.
 *
 * Data:
 *   Nodes  → .status.allocatable  (totals)
 *   Pods   → container requests   (reserved)
 *   useClusterOverview   → actual usage (metrics-server, aggregated server-side in ONE call)
 *   useClusterOverview   → fallback utilization %
 */
import React, { useMemo } from "react";
import { PieChart, Pie, Cell, ResponsiveContainer, Label } from "recharts";
import { motion } from "framer-motion";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Progress } from "@/components/ui/progress";
import { useClusterOverview } from "@/hooks/useClusterOverview";
import { useK8sResourceList } from "@/hooks/useKubernetes";
import { useClusterReachability } from "@/hooks/useClusterReachability";
import { Loader2, Server, Cpu, MemoryStick, Hexagon, Info, Layers } from "lucide-react";
import { EmptyNoClusters } from "@/components/ui/empty-state";
import { cn } from "@/lib/utils";
import { sumNodeCapacity, sumActivePodRequests, type NodeLike, type PodLike } from "@/lib/clusterCapacity";

import { useActiveClusterId } from '@/hooks/useActiveClusterId';
/* ═══════════════════════════════════════════════════════════════════════════
   Helpers
   ═══════════════════════════════════════════════════════════════════════════ */

function formatCpu(millis: number): string {
  if (millis >= 1000) return `${(millis / 1000).toFixed(1)} cores`;
  return `${Math.round(millis)}m`;
}
function formatMemory(bytes: number): string {
  if (bytes === 0) return "0";
  const gi = bytes / 1024 ** 3;
  if (gi >= 1) return `${gi.toFixed(1)} GiB`;
  const mi = bytes / 1024 ** 2;
  if (mi >= 1) return `${mi.toFixed(0)} MiB`;
  return `${(bytes / 1024).toFixed(0)} KiB`;
}

function pct(used: number, total: number): number {
  if (total <= 0) return 0;
  return Math.min(100, Math.max(0, Math.round((used / total) * 100)));
}

type Sev = "ok" | "warn" | "crit";
function toSev(p: number): Sev {
  if (p >= 90) return "crit";
  if (p >= 75) return "warn";
  return "ok";
}

const SEV_COLORS = {
  ok: { fill: "#10b981", muted: "hsl(var(--muted))" },
  warn: { fill: "#f59e0b", muted: "hsl(var(--muted))" },
  crit: { fill: "#ef4444", muted: "hsl(var(--muted))" },
} as const;

const SEV_BADGE = {
  ok: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  warn: "bg-amber-500/10 text-amber-700 dark:text-amber-400",
  crit: "bg-rose-500/10 text-rose-700 dark:text-rose-400",
} as const;

/* ═══════════════════════════════════════════════════════════════════════════
   CapacityDonut — Recharts PieChart donut, same style as ClusterHealthWidget
   ═══════════════════════════════════════════════════════════════════════════ */

interface DonutProps {
  id: string;
  percent: number;
  label: string;
  centerLine1: string;
  centerLine2: string;
  gradientFrom: string;
  gradientTo: string;
  icon: React.ComponentType<{ className?: string }>;
  tooltipText: React.ReactNode;
}

function CapacityDonut({
  id,
  percent,
  label,
  centerLine1,
  centerLine2,
  gradientFrom,
  gradientTo,
  icon: Icon,
  tooltipText,
}: DonutProps) {
  const sev = toSev(percent);
  const data = [
    { name: "Used", value: percent },
    { name: "Free", value: 100 - percent },
  ];

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <motion.div
          className="flex flex-col items-center cursor-help select-none"
          initial={{ opacity: 0, y: 12 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.5, ease: [0.25, 0.46, 0.45, 0.94] }}
        >
          {/* Icon + Label above chart */}
          <div className="flex items-center gap-1.5 mb-1">
            <Icon className="w-3.5 h-3.5 text-muted-foreground" />
            <span className="text-xs font-semibold text-muted-foreground uppercase tracking-wider">
              {label}
            </span>
          </div>

          {/* Donut */}
          <div style={{ width: 130, height: 130 }}>
            <ResponsiveContainer width="100%" height="100%">
              <PieChart>
                <defs>
                  <linearGradient id={`cap-grad-${id}`} x1="0" y1="0" x2="1" y2="1">
                    <stop offset="0%" stopColor={gradientFrom} />
                    <stop offset="100%" stopColor={gradientTo} />
                  </linearGradient>
                </defs>
                <Pie
                  data={data}
                  cx="50%"
                  cy="50%"
                  innerRadius={40}
                  outerRadius={54}
                  startAngle={90}
                  endAngle={-270}
                  dataKey="value"
                  stroke="none"
                  cornerRadius={8}
                  paddingAngle={3}
                  animationBegin={0}
                  animationDuration={1200}
                  animationEasing="ease-out"
                >
                  <Cell fill={`url(#cap-grad-${id})`} />
                  <Cell fill="hsl(var(--muted))" />
                  <Label
                    content={({ viewBox }) => {
                      if (viewBox && "cx" in viewBox && "cy" in viewBox) {
                        return (
                          <text x={viewBox.cx} y={viewBox.cy} textAnchor="middle" dominantBaseline="middle">
                            <tspan
                              x={viewBox.cx}
                              y={(viewBox.cy || 0) - 2}
                              className="fill-foreground text-2xl font-black tracking-tighter"
                            >
                              {percent}%
                            </tspan>
                            <tspan
                              x={viewBox.cx}
                              y={(viewBox.cy || 0) + 14}
                              className="fill-muted-foreground text-[10px] font-semibold uppercase tracking-[0.15em]"
                            >
                              {centerLine2}
                            </tspan>
                          </text>
                        );
                      }
                      return null;
                    }}
                  />
                </Pie>
              </PieChart>
            </ResponsiveContainer>
          </div>

          {/* Value below donut */}
          <div className="flex flex-col items-center -mt-1 gap-0.5">
            <span className="text-xs font-semibold tabular-nums text-foreground/80">
              {centerLine1}
            </span>
          </div>
        </motion.div>
      </TooltipTrigger>
      <TooltipContent side="bottom" className="max-w-[280px] text-xs leading-relaxed p-3">
        {tooltipText}
      </TooltipContent>
    </Tooltip>
  );
}

/* ═══════════════════════════════════════════════════════════════════════════
   Main
   ═══════════════════════════════════════════════════════════════════════════ */

export const ClusterCapacity = () => {
  const currentClusterId = useActiveClusterId();
  const clusterId = currentClusterId ?? undefined;
  const reachability = useClusterReachability(clusterId);
  const isUnreachable = reachability.status === 'unreachable' || reachability.status === 'error';
  // Final review, Important #4: Health and Capacity must agree on the
  // 'connecting'/'unknown' states too, not only 'unreachable' — without
  // this, Capacity could silently fall to a generic "No clusters
  // connected" empty state at the same moment Health correctly shows
  // "Connecting to cluster…", recreating the same two-cards-disagree
  // confusion the user originally reported, just for a different state.
  const isConnecting = reachability.status === 'connecting' || reachability.status === 'unknown';
  const overview = useClusterOverview(clusterId);

  // 2026-12-05: this used to gate on useConnectionStatus().isConnected — a
  // SEPARATE signal (isBackendConfigured && !!activeCluster from
  // clusterPresenceStore) that can be false for a render or two around a
  // reconnect/retry cycle even while `reachability` (the one hook every UI
  // is supposed to gate on, per useClusterReachability.ts's own doc
  // comment) already says 'connected'. When that happened, this query never
  // fired, nodeCount stayed 0, and the component fell straight through to
  // the "No clusters connected" empty state below — reproducing, via a
  // different code path, the exact Health-says-healthy/Capacity-says-
  // disconnected contradiction this file's own test suite was written to
  // lock out. Gating on `reachability` instead — the same signal already
  // driving isUnreachable/isConnecting just above — makes it impossible
  // for this component's own branches to disagree with its own data fetch.
  const isReachable = reachability.status === 'connected';
  const { data: nodesData, isLoading: nodesLoading } = useK8sResourceList(
    "nodes", undefined, { enabled: isReachable, limit: 5000 },
  );
  const { data: podsData, isLoading: podsLoading } = useK8sResourceList(
    "pods", undefined, { enabled: isReachable, limit: 5000 },
  );

  const isLoading = nodesLoading || podsLoading;

  const cap = useMemo(() => {
    const nodes = (Array.isArray(nodesData?.items) ? nodesData!.items : []) as NodeLike[];
    const pods = (Array.isArray(podsData?.items) ? podsData!.items : []) as PodLike[];

    // Allocatable for CPU/Memory (real schedulable resources); capacity.pods
    // for pod slots (kubelet --max-pods), fallback to allocatable.pods.
    const totals = sumNodeCapacity(nodes);
    const tCpu = totals.cpuMillis, tMem = totals.memBytes;
    let tPods = 0;
    for (const n of nodes) {
      const podCap = n.status?.capacity?.pods || n.status?.allocatable?.pods;
      tPods += podCap ? parseInt(String(podCap), 10) || 110 : 110;
    }

    // Active pods = every non-terminal pod (not Succeeded/Failed): terminal
    // pods hold no scheduler reservation.
    const req = sumActivePodRequests(pods);
    const rCpu = req.cpuMillis, rMem = req.memBytes, aPods = req.activePods;

    // Never present a confident percentage built from a partial total.
    const cpuUnknown = totals.nodesMissingCpu > 0;
    const memUnknown = totals.nodesMissingMem > 0;
    if (memUnknown && totals.badMemSamples.length > 0) {
      console.warn('[ClusterCapacity] could not read node memory for', totals.nodesMissingMem, 'of', totals.nodeCount, 'nodes; samples:', totals.badMemSamples);
    }

    // Actual usage comes from the overview's server-side aggregate: ONE metrics-server list
    // computed in Go with the real Quantity parser. The previous per-node fan-out issued
    // one request per node every 30s (32 on a 32-node cluster) and re-parsed capacity
    // client-side.
    const overviewUtil = overview.data?.utilization;

    let usedCpuMillis: number, usedMemBytes: number, usedCpuPct: number, usedMemPct: number;
    let hasMetrics: boolean;

    if (overviewUtil) {
      usedCpuPct = overviewUtil.cpu_percent ?? 0;
      usedMemPct = overviewUtil.memory_percent ?? 0;
      usedCpuMillis = Math.round((overviewUtil.cpu_cores ?? (tCpu * usedCpuPct) / 100000) * 1000);
      usedMemBytes = Math.round((overviewUtil.memory_gib ?? (tMem * usedMemPct) / 100 / 1024 ** 3) * 1024 ** 3);
      hasMetrics = true;
    } else {
      usedCpuMillis = 0; usedMemBytes = 0; usedCpuPct = 0; usedMemPct = 0;
      hasMetrics = false;
    }

    return {
      nodeCount: nodes.length,
      usedPods: aPods, totalPods: tPods, podPct: pct(aPods, tPods),
      totalCpu: tCpu, reservedCpu: rCpu, usedCpu: usedCpuMillis,
      reservedCpuPct: pct(rCpu, tCpu), usedCpuPct,
      totalMem: tMem, capacityMem: totals.memCapacityBytes, reservedMem: rMem, usedMem: usedMemBytes,
      reservedMemPct: pct(rMem, tMem), usedMemPct,
      hasMetrics,
      cpuUnknown, memUnknown,
      nodesMissingMem: totals.nodesMissingMem, nodesMissingCpu: totals.nodesMissingCpu,
    };
  }, [nodesData, podsData, overview.data?.utilization]);

  const hasData = cap.nodeCount > 0;

  /* ── Derived display values ── */
  const cpuPct = cap.hasMetrics ? cap.usedCpuPct : cap.cpuUnknown ? 0 : cap.reservedCpuPct;
  const memPct = cap.hasMetrics ? cap.usedMemPct : cap.memUnknown ? 0 : cap.reservedMemPct;
  const cpuLabel = cap.hasMetrics ? "used" : cap.cpuUnknown ? "unknown" : "reserved";
  const memLabel = cap.hasMetrics ? "used" : cap.memUnknown ? "unknown" : "reserved";
  const memUnknownNote = `Memory capacity could not be read on ${cap.nodesMissingMem} of ${cap.nodeCount} node${cap.nodeCount !== 1 ? "s" : ""}, so no percentage is shown rather than a wrong one.`;

  return (
    <Card className="h-full min-h-[28rem] border-none soft-shadow glass-panel relative overflow-hidden group flex flex-col">
      {/* Top accent — matches ClusterHealthWidget */}
      <div className="absolute top-0 left-0 right-0 h-1 bg-gradient-to-r from-cyan-500 via-violet-500 to-fuchsia-500" />
      <div className="absolute top-0 right-0 w-48 h-48 bg-violet-500/5 rounded-full blur-3xl -translate-y-1/2 translate-x-1/2 pointer-events-none" />

      <CardHeader className="pb-2 pt-5 px-6 relative z-10 shrink-0">
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-lg font-bold text-foreground">
            Cluster Capacity
          </h2>
          <div className="flex items-center gap-2">
            {cap.hasMetrics && (
              <div className="inline-flex items-center gap-1.5 px-2 py-1 rounded-full border text-xs font-semibold shadow-sm backdrop-blur-sm bg-success/10 border-success/20 text-success">
                <span className="relative flex h-1.5 w-1.5">
                  <span className="animate-ping absolute inline-flex h-full w-full rounded-full bg-emerald-500 opacity-60" />
                  <span className="relative inline-flex rounded-full h-1.5 w-1.5 bg-emerald-500" />
                </span>
                Live
              </div>
            )}
            <Tooltip>
              <TooltipTrigger>
                <Info className="w-3.5 h-3.5 text-muted-foreground hover:text-primary transition-colors shrink-0" />
              </TooltipTrigger>
              <TooltipContent className="max-w-[280px] text-xs leading-relaxed p-3">
                <p className="font-semibold mb-1">Understanding Capacity</p>
                <p><strong>Reserved</strong> — guaranteed to pods via resource requests.</p>
                <p><strong>Used</strong> — real-time consumption (requires metrics-server).</p>
              </TooltipContent>
            </Tooltip>
          </div>
        </div>
        <p className="text-xs text-muted-foreground mt-0.5">
          {cap.nodeCount} node{cap.nodeCount !== 1 ? "s" : ""} · {cap.usedPods} active pod{cap.usedPods !== 1 ? "s" : ""}
        </p>
      </CardHeader>

      <CardContent className="flex-1 flex flex-col pt-2 pb-6 px-6 relative z-10">
        {isLoading ? (
          <div className="flex-1 flex items-center justify-center">
            <Loader2 className="h-7 w-7 animate-spin text-muted-foreground/40" />
          </div>
        ) : isUnreachable ? (
          <div className="flex-1 flex flex-col items-center justify-center gap-2 text-center" role="status">
            <Server className="w-8 h-8 text-amber-500" />
            <p className="text-sm font-medium text-foreground">Cluster unreachable</p>
            <p className="text-xs text-muted-foreground max-w-[22rem]">
              {reachability.status === 'unreachable'
                ? `Last connected ${reachability.lastSuccessAt ? new Date(reachability.lastSuccessAt).toLocaleString() : 'previously'}.`
                : 'This cluster has never been successfully reached.'}
            </p>
          </div>
        ) : isConnecting && !hasData ? (
          <div className="flex-1 flex items-center justify-center">
            <Loader2 className="h-7 w-7 animate-spin text-muted-foreground/40" />
          </div>
        ) : !hasData ? (
          <div className="flex-1 flex items-center justify-center">
            <EmptyNoClusters
              size="sm"
              primaryAction={{ label: "Connect Cluster", href: "/clusters?addCluster=true" }}
            />
          </div>
        ) : (
          <>
            {/* ═══ Three Donut Gauges ═══ */}
            <div className="grid grid-cols-3 gap-2 shrink-0">
              <CapacityDonut
                id="pods"
                percent={cap.podPct}
                label="Pods"
                centerLine1={`${cap.usedPods} / ${cap.totalPods}`}
                centerLine2={`${cap.totalPods - cap.usedPods} free`}
                gradientFrom="hsl(var(--primary))"
                gradientTo="#00E5FF"
                icon={Hexagon}
                tooltipText={
                  <div className="space-y-1">
                    <p className="font-semibold">Pod Capacity</p>
                    <p><strong>{cap.usedPods}</strong> active of <strong>{cap.totalPods}</strong> slots across {cap.nodeCount} node{cap.nodeCount !== 1 ? "s" : ""}.</p>
                    <p className="text-muted-foreground">~110 slots per node. System pods included.</p>
                  </div>
                }
              />
              <CapacityDonut
                id="cpu"
                percent={cpuPct}
                label="CPU"
                centerLine1={formatCpu(cap.totalCpu)}
                centerLine2={cpuLabel}
                gradientFrom="#10b981"
                gradientTo="#22d3ee"
                icon={Cpu}
                tooltipText={
                  <div className="space-y-1">
                    <p className="font-semibold">CPU Capacity</p>
                    <p><strong>Total:</strong> {formatCpu(cap.totalCpu)}</p>
                    <p><strong>Reserved:</strong> {formatCpu(cap.reservedCpu)} ({cap.reservedCpuPct}%)</p>
                    {cap.hasMetrics
                      ? <p><strong>Used:</strong> {formatCpu(cap.usedCpu)} ({cap.usedCpuPct}%)</p>
                      : <p className="text-muted-foreground italic">Install metrics-server for real-time usage:<br/><code className="text-[10px]">helm install metrics-server metrics-server/metrics-server -n kube-system</code></p>
                    }
                  </div>
                }
              />
              <CapacityDonut
                id="memory"
                percent={memPct}
                label="Memory"
                centerLine1={cap.memUnknown ? "n/a" : formatMemory(cap.totalMem)}
                centerLine2={memLabel}
                gradientFrom="#a855f7"
                gradientTo="#ec4899"
                icon={MemoryStick}
                tooltipText={
                  <div className="space-y-1">
                    <p className="font-semibold">Memory Capacity</p>
                    {cap.memUnknown && <p className="text-amber-600">{memUnknownNote}</p>}
                    <p><strong>Allocatable (schedulable):</strong> {formatMemory(cap.totalMem)}</p>
                    {cap.capacityMem > cap.totalMem && (
                      <p className="text-muted-foreground">
                        Node capacity: {formatMemory(cap.capacityMem)} — {formatMemory(cap.capacityMem - cap.totalMem)} is held back by the kubelet and OS, so tools that report raw capacity (e.g. Headlamp) show a larger total.
                      </p>
                    )}
                    <p><strong>Reserved:</strong> {formatMemory(cap.reservedMem)} ({cap.reservedMemPct}%)</p>
                    {cap.hasMetrics
                      ? <p><strong>Used:</strong> {formatMemory(cap.usedMem)} ({cap.usedMemPct}%)</p>
                      : <p className="text-muted-foreground italic">Install metrics-server for real-time usage:<br/><code className="text-[10px]">helm install metrics-server metrics-server/metrics-server -n kube-system</code></p>
                    }
                  </div>
                }
              />
            </div>

            {/* ═══ Capacity Breakdown Bars — aligned with health factors ═══ */}
            <div className="space-y-2 pt-3 mt-auto border-t border-border/50">
              <p className="text-[10px] font-semibold text-muted-foreground uppercase tracking-wider">
                Resource allocation
              </p>

              <div className="space-y-3">
                {/* CPU Reserved */}
                <div className="space-y-1">
                  <div className="flex justify-between text-xs">
                    <span className="text-muted-foreground flex items-center gap-1.5">
                      <Cpu className="w-3 h-3" /> CPU reserved
                    </span>
                    <span className="font-semibold tabular-nums">
                      {formatCpu(cap.reservedCpu)} / {formatCpu(cap.totalCpu)}
                    </span>
                  </div>
                  <Progress
                    value={cap.reservedCpuPct}
                    className="h-1.5 bg-muted/50"
                    indicatorClassName={cn(
                      cap.reservedCpuPct >= 90 ? "bg-rose-500" : cap.reservedCpuPct >= 75 ? "bg-amber-500" : "bg-emerald-500"
                    )}
                  />
                  <div className="flex justify-between text-[10px] text-muted-foreground">
                    <span>{cap.reservedCpuPct}% reserved</span>
                    {cap.hasMetrics && (
                      <span className="font-medium text-foreground/70">{cap.usedCpuPct}% actual usage</span>
                    )}
                  </div>
                </div>

                {/* Memory Reserved */}
                <div className="space-y-1">
                  <div className="flex justify-between text-xs">
                    <span className="text-muted-foreground flex items-center gap-1.5">
                      <MemoryStick className="w-3 h-3" /> Memory reserved
                    </span>
                    <span className="font-semibold tabular-nums">
                      {cap.memUnknown ? `${formatMemory(cap.reservedMem)} reserved` : `${formatMemory(cap.reservedMem)} / ${formatMemory(cap.totalMem)}`}
                    </span>
                  </div>
                  {!cap.memUnknown && cap.capacityMem > cap.totalMem && (
                    <p className="text-[10px] text-muted-foreground">
                      of {formatMemory(cap.totalMem)} allocatable · {formatMemory(cap.capacityMem)} node capacity
                      (the {formatMemory(cap.capacityMem - cap.totalMem)} difference is held back by the kubelet/OS; Headlamp shows raw capacity)
                    </p>
                  )}
                  <Progress
                    value={cap.memUnknown ? 0 : cap.reservedMemPct}
                    className="h-1.5 bg-muted/50"
                    indicatorClassName={cn(
                      cap.reservedMemPct >= 90 ? "bg-rose-500" : cap.reservedMemPct >= 75 ? "bg-amber-500" : "bg-emerald-500"
                    )}
                  />
                  <div className="flex justify-between text-[10px] text-muted-foreground">
                    {cap.memUnknown ? (
                      <span className="text-amber-600" role="status">{memUnknownNote}</span>
                    ) : (
                      <span>{cap.reservedMemPct}% reserved</span>
                    )}
                    {cap.hasMetrics && (
                      <span className="font-medium text-foreground/70">{cap.usedMemPct}% actual usage</span>
                    )}
                  </div>
                </div>

                {/* Pods */}
                <div className="space-y-1">
                  <div className="flex justify-between text-xs">
                    <span className="text-muted-foreground flex items-center gap-1.5">
                      <Hexagon className="w-3 h-3" /> Pod slots
                    </span>
                    <span className="font-semibold tabular-nums">
                      {cap.usedPods} / {cap.totalPods}
                    </span>
                  </div>
                  <Progress
                    value={cap.podPct}
                    className="h-1.5 bg-muted/50"
                    indicatorClassName={cn(
                      cap.podPct >= 90 ? "bg-rose-500" : cap.podPct >= 75 ? "bg-amber-500" : "bg-emerald-500"
                    )}
                  />
                  <div className="flex justify-between text-[10px] text-muted-foreground">
                    <span>{cap.podPct}% occupied</span>
                    <span>{cap.totalPods - cap.usedPods} available</span>
                  </div>
                </div>
              </div>
            </div>

            {/* ═══ Metrics hint ═══ */}
            {!cap.hasMetrics && (
              <div className="mt-4 pt-3 border-t border-border/50">
                <p className="text-xs text-muted-foreground leading-relaxed">
                  Install{" "}
                  <code className="bg-muted/60 px-1.5 py-0.5 rounded text-[10px] font-mono">metrics-server</code>{" "}
                  for real-time CPU &amp; memory usage:
                </p>
                <code className="block mt-1 text-[10px] text-muted-foreground font-mono">
                  helm install metrics-server metrics-server/metrics-server -n kube-system
                </code>
              </div>
            )}
          </>
        )}
      </CardContent>
    </Card>
  );
};
