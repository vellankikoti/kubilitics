import { FlaskConical } from 'lucide-react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Switch } from '@/components/ui/switch';
import {
  FEATURE_FLAG_META,
  useFeatureFlag,
  useFeatureFlagsStore,
  type FeatureFlag,
} from '@/stores/featureFlagsStore';

function FlagRow({ flag }: { flag: FeatureFlag }) {
  const enabled = useFeatureFlag(flag);
  const setFlag = useFeatureFlagsStore((s) => s.setFlag);
  const meta = FEATURE_FLAG_META[flag];
  return (
    <div className="flex items-start justify-between gap-4 py-3">
      <div>
        <p className="text-sm font-medium">{meta.label}</p>
        <p className="text-xs text-muted-foreground mt-0.5 max-w-xl">{meta.description}</p>
      </div>
      <Switch
        checked={enabled}
        onCheckedChange={(v) => setFlag(flag, v)}
        aria-label={`Enable ${meta.label}`}
      />
    </div>
  );
}

/** Settings → Experimental features. Everything here is off by default. */
export function ExperimentalFeatures() {
  const flags = Object.keys(FEATURE_FLAG_META) as FeatureFlag[];
  return (
    <Card className="overflow-hidden border-none soft-shadow glass-panel" data-testid="experimental-features">
      <CardHeader className="pb-2">
        <div className="flex items-center gap-2">
          <FlaskConical className="h-4 w-4 text-amber-500" aria-hidden />
          <CardTitle className="text-base">Experimental features</CardTitle>
        </div>
        <CardDescription>
          Work in progress and not yet validated at production scale. Off by default; turn on to preview.
        </CardDescription>
      </CardHeader>
      <CardContent className="divide-y divide-border/50">
        {flags.map((f) => (
          <FlagRow key={f} flag={f} />
        ))}
      </CardContent>
    </Card>
  );
}
