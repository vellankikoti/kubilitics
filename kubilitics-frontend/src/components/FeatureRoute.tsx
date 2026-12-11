import { Navigate } from 'react-router-dom';
import { useFeatureFlag, type FeatureFlag } from '@/stores/featureFlagsStore';

/** Renders children only when the flag is on; otherwise sends the user to the dashboard. */
export function FeatureRoute({ flag, children }: { flag: FeatureFlag; children: React.ReactNode }) {
  const enabled = useFeatureFlag(flag);
  return enabled ? <>{children}</> : <Navigate to="/dashboard" replace />;
}
