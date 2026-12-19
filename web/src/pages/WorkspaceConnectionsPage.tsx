import { useMemo, useState } from 'react';
import { useQueries, useQuery } from '@tanstack/react-query';
import { ArrowUpRight, Cable, ChevronRight, CircleCheck, CircleDashed, Loader2, Wrench } from 'lucide-react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { getWorkspaceConfig, listMCPConnectionTools, listWorkspaceConnectionIdentities, listWorkspaces } from '@/api/client';
import type { ConnectionIdentity, MCPConnectionTools, PluginInfo, ToolInfo } from '@/api/types';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';

type ConnectionView = { connection: PluginInfo; tools: ToolInfo[]; status: MCPConnectionTools['status'] | 'loading' };

function isRemoteMCP(connection: PluginInfo) {
  try { return connection.kind === 'mcp' && new URL(connection.path).protocol === 'https:'; }
  catch { return false; }
}

export function WorkspaceConnectionsPage() {
  const { workspaceId } = useParams();
  const [searchParams, setSearchParams] = useSearchParams();
  const selectedKey = searchParams.get('connection') ?? '';
  function setSelectedKey(key: string) {
    setSearchParams((current) => {
      const next = new URLSearchParams(current);
      if (key) next.set('connection', key);
      else next.delete('connection');
      return next;
    });
  }
  const [selectedIdentityKey, setSelectedIdentityKey] = useState('');
  const workspaces = useQuery({ queryKey: ['workspaces'], queryFn: listWorkspaces });
  const workspace = workspaces.data?.find((candidate) => candidate.id === workspaceId);
  const snapshot = useQuery({
    queryKey: ['workspace-config', workspaceId],
    queryFn: () => getWorkspaceConfig(workspaceId!),
    enabled: Boolean(workspaceId),
    refetchInterval: 5_000,
    refetchIntervalInBackground: false,
    retry: false,
  });
  const identities = useQuery({
    queryKey: ['workspace-connection-identities', workspaceId],
    queryFn: () => listWorkspaceConnectionIdentities(workspaceId!),
    enabled: Boolean(workspaceId),
    retry: false,
  });
  const selectedIdentity = identities.data?.find((identity) => `${identity.kind}:${identity.id}` === selectedIdentityKey) ?? identities.data?.[0];
  const connections = useMemo(() => {
    return (snapshot.data?.config.plugins ?? [])
      .filter((connection) => connection.kind === 'plugin' || connection.kind === 'mcp')
      .sort(byName);
  }, [snapshot.data?.config.plugins]);
  const remote = connections.filter(isRemoteMCP);
  const liveTools = useQueries({ queries: remote.map((connection) => ({
    queryKey: ['mcp-connection-tools', workspaceId, connection.name, connection.path, selectedIdentity?.kind, selectedIdentity?.id],
    queryFn: () => listMCPConnectionTools(workspaceId!, connection.name, selectedIdentity!),
    enabled: Boolean(workspaceId && selectedIdentity),
    retry: false,
    staleTime: 15_000,
    refetchInterval: 30_000,
  })) });
  const remoteResults = new Map(remote.map((connection, index) => [connection.name, liveTools[index]]));
  const views: ConnectionView[] = connections.map((connection) => {
    if (!isRemoteMCP(connection)) return { connection, tools: connection.tools ?? [], status: 'runner_snapshot' };
    const result = remoteResults.get(connection.name);
    return { connection, tools: result?.data?.tools ?? [], status: result?.data?.status ?? (result?.isError ? 'unavailable' : 'loading') };
  });
  const selected = views.find((view) => `${view.connection.kind}:${view.connection.name}` === selectedKey) ?? null;

  return <div>
    <header className="mb-8">
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
        <div>
          <p className="text-xs font-medium uppercase tracking-wider text-muted-foreground">{workspace?.name ?? 'Workspace'}</p>
          <h1 className="mt-1 text-3xl font-semibold tracking-tight">Connections</h1>
        </div>
        <div className="flex items-center gap-2">
        <label className="shrink-0 text-xs text-muted-foreground" htmlFor="connection-context">View as</label>
        <Select disabled={!selectedIdentity} onValueChange={setSelectedIdentityKey} value={selectedIdentity ? `${selectedIdentity.kind}:${selectedIdentity.id}` : ''}>
          <SelectTrigger className="h-8 w-44 max-w-full text-xs" id="connection-context"><SelectValue placeholder={identities.isError ? 'Unavailable' : 'Loading…'}>{selectedIdentity?.kind === 'user' ? 'You' : selectedIdentity?.name}</SelectValue></SelectTrigger>
          <SelectContent>{identities.data?.map((identity) => <SelectItem key={`${identity.kind}:${identity.id}`} value={`${identity.kind}:${identity.id}`}>{identity.kind === 'user' ? `You (${identity.name})` : `${identity.name} · Service principal`}</SelectItem>)}</SelectContent>
        </Select>
        </div>
      </div>
      <p className="mt-2 max-w-2xl text-sm text-muted-foreground">Plugins and MCP servers available to this workspace.</p>
    </header>
    {identities.isError && <p className="text-xs text-destructive" role="alert">Unable to load connection contexts.</p>}
    {snapshot.isLoading ? <ConnectionsState text="Loading connections…" />
      : snapshot.isError ? <ConnectionsState text="Connect the workspace runner to inspect its connections." />
      : <ConnectionTable items={views} onSelect={(view) => setSelectedKey(`${view.connection.kind}:${view.connection.name}`)} />}
    <ConnectionDialog identity={selectedIdentity} onOpenChange={(open) => { if (!open) setSelectedKey(''); }} view={selected} workspaceId={workspaceId ?? ''} />
  </div>;
}

function ConnectionTable({ items, onSelect }: { items: ConnectionView[]; onSelect: (view: ConnectionView) => void }) {
  return <div className="overflow-x-auto rounded-md border bg-card">
    <table className="w-full min-w-[38rem] table-fixed text-left text-xs">
      <thead className="border-b bg-muted/30 text-[10px] uppercase tracking-wider text-muted-foreground"><tr><th className="px-4 py-2.5 font-medium">Connection</th><th className="w-28 px-4 py-2.5 font-medium">Type</th><th className="w-48 px-4 py-2.5 font-medium">Status</th><th className="w-20 px-4 py-2.5 text-right font-medium">Tools</th><th className="w-8" /></tr></thead>
      <tbody className="divide-y">
        {items.map((view) => <tr className="cursor-pointer transition-colors hover:bg-accent/40" key={`${view.connection.kind}:${view.connection.name}`} onClick={() => onSelect(view)}>
          <td className="min-w-0 px-4 py-3"><button className="block w-full min-w-0 text-left focus-visible:rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" onClick={(event) => { event.stopPropagation(); onSelect(view); }} type="button"><span className="block truncate font-semibold text-foreground">{view.connection.name}</span><span className="mt-1 block truncate text-[10px] text-muted-foreground" title={view.connection.path}>{view.connection.path || 'Internal connection'}</span></button></td>
          <td className="px-4 py-3"><span className="inline-flex rounded border px-1.5 py-0.5 text-[10px] text-muted-foreground">{view.connection.kind === 'mcp' ? 'MCP' : 'Plugin'}</span></td>
          <td className="px-4 py-3"><ConnectionStatus compact view={view} /></td>
          <td className="px-4 py-3 text-right tabular-nums text-foreground">{hasToolCount(view) ? view.tools.length : '—'}</td>
          <td className="pr-3 text-muted-foreground"><ChevronRight className="size-3.5" /></td>
        </tr>)}
        {items.length === 0 && <tr><td className="px-4 py-10 text-center text-muted-foreground" colSpan={5}>No connections configured.</td></tr>}
      </tbody>
    </table>
  </div>;
}

function ConnectionDialog({ view, onOpenChange, workspaceId, identity }: { view: ConnectionView | null; onOpenChange: (open: boolean) => void; workspaceId: string; identity?: ConnectionIdentity }) {
  const connection = view?.connection;
  return <Dialog open={Boolean(view)} onOpenChange={onOpenChange}>
    <DialogContent className="max-h-[85svh] overflow-y-auto sm:max-w-2xl">
      {view && connection && <><DialogHeader><DialogTitle className="flex items-center gap-2"><Cable className="size-4 text-muted-foreground" />{connection.name}</DialogTitle><DialogDescription>{connection.kind === 'mcp' ? 'MCP server connection' : 'Squadron plugin connection'}</DialogDescription></DialogHeader>
        <div className="space-y-5">
          <dl className="divide-y rounded-md border">
            {connection.kind === 'mcp' && <DetailRow label="Context">{identity?.kind === 'service_principal' ? `${identity.name} · Service principal` : identity ? `Myself · ${identity.name}` : 'Loading identity…'}</DetailRow>}
            <DetailRow label="Status"><ConnectionStatus view={view} /></DetailRow>
            <DetailRow label="Origin"><span className="break-all">{connection.path || 'Internal'}</span></DetailRow>
            <DetailRow label="Version">{connection.version || 'Not specified'}</DetailRow>
            <DetailRow label="Tools">{hasToolCount(view) ? view.tools.length : 'Not available'}</DetailRow>
          </dl>
          {view.tools.length > 0 && <section><p className="mb-2 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">{view.status === 'runner_snapshot' ? 'Runner-reported tools' : 'Tools for this identity'}</p><div className="divide-y rounded-md border">{view.tools.map((tool) => <div className="p-3" key={tool.name}><p className="flex items-center gap-2 text-xs font-medium"><Wrench className="size-3 text-muted-foreground" />{tool.name}</p>{tool.description && <p className="mt-1.5 text-[11px] leading-5 text-muted-foreground">{tool.description}</p>}</div>)}</div></section>}
          {connection.kind === 'mcp' && (view.status === 'authorization_required' || view.status === 'needs_action') && <div className="rounded-md border px-3 py-3 text-xs">
            <p>{view.status === 'authorization_required' ? 'This identity needs to authorize the connection before its tools can be listed.' : 'This identity needs to reconnect before its tools can be listed.'}</p>
            {identity?.canManage ? <Button asChild className="mt-3" size="sm" variant="outline"><Link to={identity.kind === 'service_principal' ? `/service-principals/${identity.id}` : '/profile'}><ArrowUpRight />Manage authorization</Link></Button>
              : <p className="mt-2 text-muted-foreground">Ask an administrator to authorize this service principal.</p>}
          </div>}
          {connection.kind === 'mcp' && view.status === 'unavailable' && <p className="text-xs text-muted-foreground">The server's tools could not be inspected right now. Try again later.</p>}
          {connection.kind === 'mcp' && view.status === 'endpoint_not_found' && <p className="text-xs text-muted-foreground">The configured MCP endpoint returned 404. Check its URL in the workspace configuration.</p>}
          {connection.kind === 'plugin' && connection.version === 'local' && <Button asChild className="w-full" variant="outline"><Link to={`/w/${workspaceId}/connections/plugin/${encodeURIComponent(connection.name)}`}><ArrowUpRight />View local source</Link></Button>}
        </div></>}
    </DialogContent>
  </Dialog>;
}

function ConnectionStatus({ view, compact = false }: { view: ConnectionView; compact?: boolean }) {
  return <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px]">{!compact && (view.status === 'loading' ? <Loader2 className="size-3.5 animate-spin" /> : hasToolCount(view) ? <CircleCheck className="size-3.5" /> : <CircleDashed className="size-3.5" />)}{statusLabel(view)}</span>;
}

function hasToolCount(view: ConnectionView) { return view.status === 'available' || view.status === 'runner_snapshot'; }
function statusLabel(view: ConnectionView) {
  switch (view.status) {
    case 'available': return 'Tools inspected';
    case 'runner_snapshot': return 'Runner snapshot';
    case 'authorization_required': return 'Authorization required';
    case 'needs_action': return 'Reconnect required';
    case 'unavailable': return 'Tools unavailable';
    case 'endpoint_not_found': return 'Endpoint not found';
    case 'loading': return 'Checking tools…';
  }
}

function DetailRow({ children, label }: { children: React.ReactNode; label: string }) { return <div className="grid gap-1 px-3 py-2.5 sm:grid-cols-[8rem_1fr]"><dt className="text-[10px] uppercase tracking-wider text-muted-foreground">{label}</dt><dd className="text-xs">{children}</dd></div>; }
function ConnectionsState({ text }: { text: string }) { return <div className="grid min-h-72 place-items-center rounded-md border bg-card px-6 text-center text-sm text-muted-foreground">{text}</div>; }
function byName(a: PluginInfo, b: PluginInfo) { return a.name.localeCompare(b.name); }
