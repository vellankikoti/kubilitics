/**
 * ClusterTable — the landing list: every cluster with a truthful verdict.
 *
 * Presentational only. The page decides each row's verdict (backend preflight
 * result, or a presence-based fallback) and passes rows in; this component
 * groups, sorts and renders them.
 *
 * Design rules (docs/superpowers/specs/2026-12-09-cluster-landing-preflight-design.md):
 *  - Ready clusters first, with a one-click Connect.
 *  - A failure always says why and shows a copyable fix (text only — Kubilitics
 *    never logs in for you).
 *  - "Checking…" is never styled as a failure.
 *  - Controls are visible, not hover-revealed.
 */
import { useState } from 'react';
import {
  ChevronDown,
  ChevronRight,
  Copy,
  Eye,
  EyeOff,
  Loader2,
  RefreshCw,
  Star,
  Trash2,
} from 'lucide-react';
import { toast } from 'sonner';

import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import type { PreflightResult, PreflightState } from '@/services/api/preflight';

// ─── Types ───────────────────────────────────────────────────────────────────

export type RowVerdictState = PreflightState | 'unchecked';
export interface RowVerdict extends Omit<PreflightResult, 'state'> {
  state: RowVerdictState;
}

export interface ClusterRow {
  key: string;
  /** Friendly name for display. */
  displayName: string;
  /** Raw context name, shown as the hover title. */
  fullName: string;
  serverUrl: string;
  provider?: string;
  providerLabel?: string;
  logo?: string;
  source: string;
  isConnected: boolean;
  isFavorite: boolean;
  isHidden: boolean;
  /** Desktop-only: this context can be removed from the kubeconfig file. */
  canRemove: boolean;
  verdict: RowVerdict;
}

export interface ClusterTableProps {
  rows: ClusterRow[];
  pendingKey: string | null;
  isChecking: boolean;
  onConnect: (row: ClusterRow) => void;
  onToggleFavorite: (key: string) => void;
  onHide: (key: string) => void;
  onUnhide: (key: string) => void;
  onRemove: (row: ClusterRow) => void;
  onRecheckAll: () => void;
}

// ─── Grouping ────────────────────────────────────────────────────────────────

const ATTENTION: ReadonlySet<RowVerdictState> = new Set([
  'login_required', 'plugin_missing', 'plugin_failed', 'invalid_config',
]);

function isFailure(s: RowVerdictState): boolean {
  return ATTENTION.has(s) || s === 'unreachable';
}

function byPriority(a: ClusterRow, b: ClusterRow): number {
  if (a.isConnected !== b.isConnected) return a.isConnected ? -1 : 1;
  if (a.isFavorite !== b.isFavorite) return a.isFavorite ? -1 : 1;
  return a.fullName.localeCompare(b.fullName);
}

export interface GroupedRows {
  ready: ClusterRow[];
  attention: ClusterRow[];
  unreachable: ClusterRow[];
  checking: ClusterRow[];
  hidden: ClusterRow[];
}

/** Ready → needs attention → unreachable → checking; hidden rows set aside. */
export function groupRows(rows: ClusterRow[]): GroupedRows {
  const g: GroupedRows = { ready: [], attention: [], unreachable: [], checking: [], hidden: [] };
  for (const r of rows) {
    const s = r.verdict.state;
    if (r.isHidden) g.hidden.push(r);
    else if (s === 'ready') g.ready.push(r);
    else if (ATTENTION.has(s)) g.attention.push(r);
    else if (s === 'unreachable') g.unreachable.push(r);
    else g.checking.push(r);
  }
  for (const list of Object.values(g)) list.sort(byPriority);
  return g;
}

function summaryText(g: GroupedRows): string {
  const needsLogin = g.attention.filter((r) => r.verdict.state !== 'invalid_config').length;
  const misconfigured = g.attention.length - needsLogin;
  const parts = [`${g.ready.length} ready`];
  if (needsLogin) parts.push(`${needsLogin} need login`);
  if (g.unreachable.length) parts.push(`${g.unreachable.length} unreachable`);
  if (misconfigured) parts.push(`${misconfigured} misconfigured`);
  if (g.checking.length) parts.push(`${g.checking.length} checking`);
  return parts.join(' · ');
}

// ─── Status presentation ─────────────────────────────────────────────────────

interface StatusStyle { label: string; pill: string; dot: string }

function statusStyle(v: RowVerdict, isConnected: boolean): StatusStyle {
  switch (v.state) {
    case 'ready':
      return {
        label: isConnected ? 'Active' : 'Ready',
        pill: 'bg-[hsl(var(--success))]/10 text-[hsl(var(--success))] border-[hsl(var(--success))]/30',
        dot: 'bg-[hsl(var(--success))]',
      };
    case 'login_required':
      return { label: 'Login required', pill: 'bg-[hsl(var(--warning))]/10 text-[hsl(var(--warning))] border-[hsl(var(--warning))]/30', dot: 'bg-[hsl(var(--warning))]' };
    case 'plugin_missing':
      return { label: 'Plugin missing', pill: 'bg-[hsl(var(--warning))]/10 text-[hsl(var(--warning))] border-[hsl(var(--warning))]/30', dot: 'bg-[hsl(var(--warning))]' };
    case 'plugin_failed':
      return { label: 'Login plugin failed', pill: 'bg-[hsl(var(--warning))]/10 text-[hsl(var(--warning))] border-[hsl(var(--warning))]/30', dot: 'bg-[hsl(var(--warning))]' };
    case 'invalid_config':
      return { label: 'Invalid config', pill: 'bg-[hsl(var(--warning))]/10 text-[hsl(var(--warning))] border-[hsl(var(--warning))]/30', dot: 'bg-[hsl(var(--warning))]' };
    case 'unreachable':
      return { label: 'Unreachable', pill: 'bg-[hsl(var(--destructive))]/10 text-[hsl(var(--destructive))] border-[hsl(var(--destructive))]/30', dot: 'bg-[hsl(var(--destructive))]' };
    case 'unchecked':
      return { label: 'Not checked', pill: 'bg-muted text-muted-foreground border-border/60', dot: 'bg-muted-foreground/40' };
    default:
      return { label: 'Checking…', pill: 'bg-[hsl(var(--info))]/10 text-[hsl(var(--info))] border-[hsl(var(--info))]/30', dot: 'bg-[hsl(var(--info))] animate-pulse' };
  }
}

function checkedAgo(iso?: string): string | null {
  if (!iso) return null;
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return null;
  const s = Math.max(0, Math.round((Date.now() - ms) / 1000));
  return s < 60 ? `checked ${s}s ago` : `checked ${Math.round(s / 60)}m ago`;
}

// ─── Row ─────────────────────────────────────────────────────────────────────

interface RowProps extends Omit<ClusterTableProps, 'rows' | 'isChecking' | 'onRecheckAll'> {
  row: ClusterRow;
}

function ClusterRowView({ row, pendingKey, onConnect, onToggleFavorite, onHide, onUnhide, onRemove }: RowProps) {
  const v = row.verdict;
  const st = statusStyle(v, row.isConnected);
  const failed = isFailure(v.state);
  const isPending = pendingKey === row.key;
  const busy = pendingKey !== null;
  const ago = checkedAgo(v.checked_at);

  const copyHint = async () => {
    if (!v.hint) return;
    try {
      await navigator.clipboard.writeText(v.hint);
      toast.success('Copied — run it in your terminal, then press Recheck');
    } catch {
      toast.error('Could not copy to the clipboard');
    }
  };

  return (
    <div
      role="listitem"
      data-testid="cluster-picker-card"
      data-verdict={v.state}
      onClick={() => { if (!failed && !busy) onConnect(row); }}
      className={cn(
        'flex items-start gap-3 px-4 py-3 rounded-xl border bg-card transition-colors',
        isPending ? 'border-primary/40 bg-primary/5' : 'border-border/50',
        !failed && !busy && 'cursor-pointer hover:border-primary/30 hover:bg-muted/30',
        busy && !isPending && 'opacity-60',
      )}
    >
      {/* Provider logo + status dot */}
      <div className="relative shrink-0 mt-0.5">
        <div className="h-9 w-9 rounded-lg bg-muted/50 border border-border/40 flex items-center justify-center overflow-hidden">
          {row.logo
            ? <img src={row.logo} alt={row.providerLabel ?? ''} className="h-5 w-5 object-contain" />
            : <span className="text-sm font-bold text-muted-foreground">{row.displayName.slice(0, 1).toUpperCase()}</span>}
        </div>
        <span aria-hidden className={cn('absolute -bottom-0.5 -right-0.5 h-2.5 w-2.5 rounded-full border-2 border-background', st.dot)} />
      </div>

      {/* Name, server, reason + fix */}
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2 min-w-0">
          <span className="text-sm font-semibold text-foreground truncate" title={row.fullName}>{row.displayName}</span>
          {row.isConnected && (
            <Badge variant="secondary" className="bg-primary/10 text-primary border-primary/20 text-[10px] px-1.5 shrink-0">Active</Badge>
          )}
        </div>
        <div className="text-xs font-mono text-muted-foreground truncate mt-0.5" title={row.serverUrl}>{row.serverUrl}</div>
        <div className="text-[11px] text-muted-foreground/80 mt-0.5">
          {[row.providerLabel, row.source].filter(Boolean).join(' · ')}
        </div>
        {failed && v.reason && <p className="text-xs text-foreground/80 mt-1.5">{v.reason}</p>}
        {failed && v.hint && (
          <div className="mt-1.5 flex items-center gap-2">
            <code className="text-[11px] font-mono bg-muted/60 border border-border/50 rounded px-2 py-1 truncate">{v.hint}</code>
            <Button
              type="button" size="sm" variant="outline" className="h-7 gap-1 px-2 text-xs shrink-0"
              aria-label={`Copy fix command for ${row.displayName}`}
              onClick={(e) => { e.stopPropagation(); void copyHint(); }}
            >
              <Copy className="h-3 w-3" /> Copy
            </Button>
          </div>
        )}
      </div>

      {/* Status + version */}
      <div className="shrink-0 w-36 text-right space-y-1">
        <span
          className={cn('inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium', st.pill)}
          title={[st.label, ago].filter(Boolean).join(' — ')}
        >
          {st.label}
        </span>
        {v.state === 'ready' && (
          <div className="text-[11px] text-muted-foreground tabular-nums">
            {v.server_version && <span>{v.server_version}</span>}
            {v.server_version && v.latency_ms !== undefined && ' · '}
            {v.latency_ms !== undefined && <span>{v.latency_ms} ms</span>}
          </div>
        )}
        {ago && <div className="text-[10px] text-muted-foreground/70">{ago}</div>}
      </div>

      {/* Actions — always visible */}
      <div className="shrink-0 flex items-center gap-1.5">
        {isPending && <Loader2 className="h-4 w-4 animate-spin text-primary" />}
        {row.isHidden ? (
          <Button type="button" size="sm" variant="outline" className="h-8 gap-1 text-xs" aria-label={`Restore ${row.displayName}`}
            onClick={(e) => { e.stopPropagation(); onUnhide(row.key); }}>
            <Eye className="h-3.5 w-3.5" /> Restore
          </Button>
        ) : (
          <>
            {!failed && (
              <Button type="button" size="sm" className="h-8 text-xs" disabled={busy} aria-label={`Connect ${row.displayName}`}
                onClick={(e) => { e.stopPropagation(); onConnect(row); }}>
                Connect
              </Button>
            )}
            {failed && (
              <Button type="button" size="sm" variant="ghost" className="h-8 text-xs text-muted-foreground" disabled={busy}
                aria-label={`Try ${row.displayName} anyway`}
                onClick={(e) => { e.stopPropagation(); onConnect(row); }}>
                Try anyway
              </Button>
            )}
            <button type="button" aria-label={`${row.isFavorite ? 'Unpin' : 'Pin'} ${row.displayName}`}
              aria-pressed={row.isFavorite}
              onClick={(e) => { e.stopPropagation(); onToggleFavorite(row.key); }}
              className="p-1.5 rounded-md text-muted-foreground hover:text-foreground hover:bg-muted/60">
              <Star className={cn('h-4 w-4', row.isFavorite && 'fill-[hsl(var(--warning))] text-[hsl(var(--warning))]')} />
            </button>
            {failed && (
              <button type="button" aria-label={`Hide ${row.displayName}`} title="Hide this cluster from the list (your kubeconfig is not changed)"
                onClick={(e) => { e.stopPropagation(); onHide(row.key); }}
                className="p-1.5 rounded-md text-muted-foreground hover:text-foreground hover:bg-muted/60">
                <EyeOff className="h-4 w-4" />
              </button>
            )}
            {row.canRemove && (
              <button type="button" aria-label={`Remove ${row.displayName} from kubeconfig`} disabled={busy}
                title="Remove from kubeconfig — this is a dead or duplicate context, not this device's active cluster"
                onClick={(e) => { e.stopPropagation(); onRemove(row); }}
                className="p-1.5 rounded-md text-muted-foreground/70 hover:text-destructive hover:bg-destructive/10 disabled:pointer-events-none disabled:opacity-40">
                <Trash2 className="h-4 w-4" />
              </button>
            )}
          </>
        )}
      </div>
    </div>
  );
}

// ─── Table ───────────────────────────────────────────────────────────────────

function GroupLabel({ children }: { children: React.ReactNode }) {
  return <h3 className="px-1 pt-3 pb-1 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">{children}</h3>;
}

function CollapsibleLabel({ label, count, open, onToggle }: { label: string; count: number; open: boolean; onToggle: () => void }) {
  return (
    <button
      type="button" onClick={onToggle} aria-expanded={open}
      className="flex items-center gap-1 px-1 pt-3 pb-1 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground hover:text-foreground"
    >
      {open ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
      {label} ({count})
    </button>
  );
}

export function ClusterTable(props: ClusterTableProps) {
  const { rows, isChecking, onRecheckAll } = props;
  const [showUnreachable, setShowUnreachable] = useState(false);
  const [showHidden, setShowHidden] = useState(false);
  const g = groupRows(rows);
  const rowProps = (row: ClusterRow): RowProps => ({ ...props, row });

  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between gap-3 px-1 pb-1">
        <p data-testid="cluster-summary" className="text-sm text-foreground/80" aria-live="polite">
          {rows.length === 0 ? 'No clusters' : summaryText(g)}
        </p>
        <Button type="button" size="sm" variant="outline" className="h-8 gap-1.5 text-xs" disabled={isChecking} onClick={onRecheckAll}>
          <RefreshCw className={cn('h-3.5 w-3.5', isChecking && 'animate-spin')} />
          Recheck all
        </Button>
      </div>

      <div role="list" aria-label="Available clusters" className="space-y-2">
        {g.ready.length > 0 && <GroupLabel>Ready ({g.ready.length})</GroupLabel>}
        {g.ready.map((r) => <ClusterRowView key={r.key} {...rowProps(r)} />)}

        {g.attention.length > 0 && <GroupLabel>Needs attention ({g.attention.length})</GroupLabel>}
        {g.attention.map((r) => <ClusterRowView key={r.key} {...rowProps(r)} />)}

        {g.checking.length > 0 && <GroupLabel>Checking ({g.checking.length})</GroupLabel>}
        {g.checking.map((r) => <ClusterRowView key={r.key} {...rowProps(r)} />)}

        {g.unreachable.length > 0 && (
          <CollapsibleLabel label="Unreachable" count={g.unreachable.length} open={showUnreachable} onToggle={() => setShowUnreachable((o) => !o)} />
        )}
        {showUnreachable && g.unreachable.map((r) => <ClusterRowView key={r.key} {...rowProps(r)} />)}

        {g.hidden.length > 0 && (
          <CollapsibleLabel label="Hidden" count={g.hidden.length} open={showHidden} onToggle={() => setShowHidden((o) => !o)} />
        )}
        {showHidden && g.hidden.map((r) => <ClusterRowView key={r.key} {...rowProps(r)} />)}
      </div>
    </div>
  );
}
