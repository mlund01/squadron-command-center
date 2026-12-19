import { useQuery } from '@tanstack/react-query';
import { GitBranch } from 'lucide-react';
import { useParams } from 'react-router-dom';
import { listWorkspaces } from '@/api/client';
import { PageHeader } from '@/components/PageHeader';
import { RunnerConnectionCard } from '@/components/RunnerConnectionCard';
import { WorkspaceModelProvidersCard } from '@/components/WorkspaceModelProvidersCard';
import { WorkspaceVariablesCard } from '@/components/WorkspaceVariablesCard';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';

export function WorkspacePage() {
  const { workspaceId } = useParams();
  const workspaces = useQuery({
    queryKey: ['workspaces'],
    queryFn: listWorkspaces,
    refetchInterval: 2_000,
    refetchIntervalInBackground: false,
  });
  const workspace = workspaces.data?.find((candidate) => candidate.id === workspaceId) ?? null;

  if (workspaces.isLoading) return <p className="text-sm text-muted-foreground">Loading workspace…</p>;
  if (!workspace) return <p className="text-sm text-destructive">Workspace not found.</p>;

  return (
    <div>
      <PageHeader description="Manage the repository and Squadron runner connected to this workspace." eyebrow={workspace.name} title="Workspace" />
      <div className="grid gap-4 lg:grid-cols-2">
        <RunnerConnectionCard key={workspace.id} workspace={workspace} />
        <Card>
          <CardHeader>
            <div className="flex items-start justify-between gap-3">
              <div><CardTitle>Repository</CardTitle><CardDescription className="mt-2">The source repository and branch used by this workspace.</CardDescription></div>
              <GitBranch className="size-5 text-muted-foreground" />
            </div>
          </CardHeader>
          <CardContent className="space-y-3 text-sm">
            <p className="break-all text-foreground">{workspace.repositoryUrl || 'Repository not connected'}</p>
            <p className="text-muted-foreground">Default branch: <span className="text-foreground">{workspace.defaultBranch}</span></p>
          </CardContent>
        </Card>
        <WorkspaceModelProvidersCard workspaceId={workspace.id} />
        <WorkspaceVariablesCard workspaceId={workspace.id} />
      </div>
    </div>
  );
}
