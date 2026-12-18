import { useState } from 'react';
import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { ExternalLink, Loader2, ShieldCheck } from 'lucide-react';
import { connectMCPAuthorization, getAdminAccess, getMCPAuthorizationReadiness, getWorkspaceConfig, listWorkspaces, startMCPAuthorization } from '@/api/client';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';

interface ConnectionChoice {
  key: string;
  workspaceId: string;
  workspaceName: string;
  name: string;
  host: string;
}

function publicMCPHost(path: string): string | null {
  try {
    const url = new URL(path);
    return url.protocol === 'https:' ? url.host : null;
  } catch {
    return null;
  }
}

export function ConnectMCPAuthorizationDialog({ open, onOpenChange, principalId, identityName, initialWorkspaceId = '', initialConnectionName = '' }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  principalId?: string;
  identityName: string;
  initialWorkspaceId?: string;
  initialConnectionName?: string;
}) {
  const queryClient = useQueryClient();
  const reconnecting = Boolean(initialWorkspaceId && initialConnectionName);
  const fixedKey = reconnecting ? `${initialWorkspaceId}:${initialConnectionName}` : '';
  const [selectedKey, setSelectedKey] = useState(fixedKey);
  const [manualChoice, setManualChoice] = useState(false);
  const [clientId, setClientId] = useState('');
  const [clientSecret, setClientSecret] = useState('');
  const [method, setMethod] = useState<'oauth' | 'static_header' | 'client_credentials'>('oauth');
  const [headerName, setHeaderName] = useState('X-API-Key');
  const [headerValue, setHeaderValue] = useState('');
  const [scopes, setScopes] = useState('');

  const workspaces = useQuery({ queryKey: ['workspaces'], queryFn: listWorkspaces, enabled: open });
  const grants = useQuery({ queryKey: ['admin-access'], queryFn: getAdminAccess, enabled: open && Boolean(principalId) });
  const eligibleWorkspaces = (workspaces.data ?? []).filter((workspace) => !principalId || grants.data?.servicePrincipals.some((grant) => grant.workspaceId === workspace.id && grant.servicePrincipalId === principalId));
  const configs = useQueries({ queries: eligibleWorkspaces.map((workspace) => ({
    queryKey: ['workspace-config', workspace.id], queryFn: () => getWorkspaceConfig(workspace.id), enabled: open, retry: false,
  })) });
  const choices: ConnectionChoice[] = eligibleWorkspaces.flatMap((workspace, index) =>
    (configs[index]?.data?.config.plugins ?? []).flatMap((connector) => {
      const host = connector.kind === 'mcp' ? publicMCPHost(connector.path) : null;
      return host ? [{ key: `${workspace.id}:${connector.name}`, workspaceId: workspace.id, workspaceName: workspace.name, name: connector.name, host }] : [];
    }),
  );
  const selected = choices.find((choice) => choice.key === (fixedKey || selectedKey)) ?? (reconnecting ? undefined : choices[0]);
  const loadingChoices = workspaces.isLoading || (Boolean(principalId) && grants.isLoading) || configs.some((query) => query.isPending);
  const readiness = useQuery({
    queryKey: ['mcp-authorization-readiness', principalId ?? 'me', selected?.workspaceId, selected?.name],
    queryFn: () => getMCPAuthorizationReadiness(selected!.workspaceId, selected!.name, principalId),
    enabled: open && Boolean(selected) && method === 'oauth', retry: false, staleTime: 15_000,
  });
  const needsManualClient = readiness.data?.method === 'manual';
  const showManualClient = needsManualClient || manualChoice;
  const start = useMutation<{ authorizationUrl: string } | { status: string }, Error>({
    mutationFn: () => method === 'oauth'
      ? startMCPAuthorization(selected!.workspaceId, selected!.name, { clientId: showManualClient ? clientId.trim() : '', clientSecret: showManualClient ? clientSecret : '' }, principalId)
      : connectMCPAuthorization(selected!.workspaceId, selected!.name, { method, headerName: headerName.trim(), headerValue, clientId: clientId.trim(), clientSecret, scopes }, principalId),
    onSuccess: (result) => {
      if ('authorizationUrl' in result) window.location.assign(result.authorizationUrl);
      else {
        void queryClient.invalidateQueries({ queryKey: ['connector-authorizations', principalId ?? 'me'] });
        onOpenChange(false);
      }
    },
  });
  const ready = Boolean(selected && (method === 'oauth' ? readiness.data && !readiness.isFetching && (!showManualClient || clientId.trim())
    : method === 'static_header' ? headerName.trim() && headerValue : principalId && clientId.trim() && clientSecret));

  return <Dialog onOpenChange={onOpenChange} open={open}>
    <DialogContent className="h-[min(30rem,calc(100dvh-2rem))] grid-rows-[auto_minmax(0,1fr)_auto] sm:max-w-xl">
      <DialogHeader>
        <DialogTitle>{reconnecting ? `Reconnect ${initialConnectionName}` : 'Authorize a connection'}</DialogTitle>
        <DialogDescription>{reconnecting ? 'Renew this connector authorization.' : 'Choose a workspace connection to authorize.'}</DialogDescription>
      </DialogHeader>

      <div className="min-h-0 space-y-4 overflow-y-auto py-1">
        <div className="flex items-center justify-between gap-3 rounded-md border bg-muted/30 px-3 py-2.5 text-xs">
          <span className="text-muted-foreground">Authorizing as</span>
          <span className="truncate font-medium">{identityName} <span className="font-normal text-muted-foreground">· {principalId ? 'Service principal' : 'Personal'}</span></span>
        </div>

        <div className="space-y-1.5">
          <label className="text-xs font-medium" htmlFor="mcp-connection-choice">Connection</label>
          {selected && (reconnecting || choices.length === 1) ? <div className="rounded-md border px-3 py-2.5 text-xs">
            <p className="font-medium">{selected.name} <span className="font-normal text-muted-foreground">· {selected.workspaceName}</span></p>
            <p className="mt-1 font-mono text-[11px] text-muted-foreground">{selected.host}</p>
          </div> : choices.length > 1 ? <Select onValueChange={(value) => { setSelectedKey(value); setManualChoice(false); start.reset(); }} value={selected?.key}>
            <SelectTrigger className="w-full" id="mcp-connection-choice"><SelectValue placeholder="Choose a connection" /></SelectTrigger>
            <SelectContent>{choices.map((choice) => <SelectItem key={choice.key} value={choice.key}>{choice.name} · {choice.workspaceName} · {choice.host}</SelectItem>)}</SelectContent>
          </Select> : <div className="rounded-md border px-3 py-3 text-xs text-muted-foreground">
            {loadingChoices ? 'Loading available connections…' : configs.some((query) => query.isError) ? 'Connection configuration is unavailable. Try again when the workspace is connected.' : 'No eligible HTTPS MCP connections are available.'}
          </div>}
        </div>

        {selected && <div className="space-y-1.5">
          <label className="text-xs font-medium" htmlFor="mcp-connection-method">Authorization method</label>
          <Select onValueChange={(value) => { setMethod(value as typeof method); start.reset(); }} value={method}>
            <SelectTrigger className="w-full" id="mcp-connection-method"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="oauth">Sign in with OAuth</SelectItem>
              <SelectItem value="static_header">API key</SelectItem>
              {principalId && <SelectItem value="client_credentials">Service principal client credentials</SelectItem>}
            </SelectContent>
          </Select>
        </div>}

        {selected && method === 'static_header' && <div className="space-y-3 rounded-md border p-3">
          <p className="text-xs text-muted-foreground">Command Center verifies and stores this key. The worker receives no copy.</p>
          <div className="space-y-1.5"><label className="text-xs font-medium" htmlFor="mcp-header-name">Header name</label><Input id="mcp-header-name" onChange={(event) => setHeaderName(event.target.value)} value={headerName} /></div>
          <div className="space-y-1.5"><label className="text-xs font-medium" htmlFor="mcp-header-value">API key or header value</label><Input autoComplete="off" id="mcp-header-value" onChange={(event) => setHeaderValue(event.target.value)} type="password" value={headerValue} /></div>
        </div>}

        {selected && method === 'client_credentials' && <div className="space-y-3 rounded-md border p-3">
          <p className="text-xs text-muted-foreground">Use a client registered with this MCP provider for the selected service principal.</p>
          <div className="space-y-1.5"><label className="text-xs font-medium" htmlFor="mcp-machine-client-id">Client ID</label><Input autoComplete="off" id="mcp-machine-client-id" onChange={(event) => setClientId(event.target.value)} value={clientId} /></div>
          <div className="space-y-1.5"><label className="text-xs font-medium" htmlFor="mcp-machine-client-secret">Client secret</label><Input autoComplete="off" id="mcp-machine-client-secret" onChange={(event) => setClientSecret(event.target.value)} type="password" value={clientSecret} /></div>
          <div className="space-y-1.5"><label className="text-xs font-medium" htmlFor="mcp-machine-scopes">Scopes <span className="font-normal text-muted-foreground">(optional)</span></label><Input id="mcp-machine-scopes" onChange={(event) => setScopes(event.target.value)} placeholder="Space separated" value={scopes} /></div>
        </div>}

        {selected && method === 'oauth' && <div className="rounded-md border bg-muted/20 px-3 py-3 text-xs" aria-live="polite">
          {readiness.isPending || readiness.isFetching ? <div className="flex items-center gap-2 text-muted-foreground"><Loader2 className="size-3.5 animate-spin" />Checking authorization options…</div>
            : readiness.isError ? <p className="text-destructive" role="alert">Authorization options are unavailable for this server. Choose another connection or try again later.</p>
              : readiness.data && <div className="flex items-start gap-2.5">
                <ShieldCheck className="mt-0.5 size-4 shrink-0 text-primary" />
                <div className="min-w-0 space-y-1">
                  <p className="font-medium">{readiness.data.method === 'existing' ? 'Saved client available' : needsManualClient ? 'Registered client needed' : 'Automatic registration available'}</p>
                  <p className="text-muted-foreground">{needsManualClient ? 'This provider requires a registered client ID.' : readiness.data.method === 'existing' ? 'You can reuse the saved client or provide another registered client.' : 'This provider supports automatic registration. You can also use a registered client.'}</p>
                  <p className="flex items-center gap-1 break-all pt-1 text-muted-foreground"><ExternalLink className="size-3 shrink-0" />Authorization provider: <span className="font-medium text-foreground">{readiness.data.providerHost}</span></p>
                </div>
              </div>}
        </div>}

        {method === 'oauth' && readiness.data && !needsManualClient && <div className="space-y-1.5">
          <label className="text-xs font-medium" htmlFor="mcp-authorization-method">OAuth client</label>
          <Select onValueChange={(value) => { setManualChoice(value === 'registered'); start.reset(); }} value={manualChoice ? 'registered' : 'default'}>
            <SelectTrigger className="w-full" id="mcp-authorization-method"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="default">{readiness.data.method === 'existing' ? 'Reuse saved client' : 'Automatic client registration'}</SelectItem>
              <SelectItem value="registered">Use a registered client</SelectItem>
            </SelectContent>
          </Select>
        </div>}
        {method === 'oauth' && readiness.data && showManualClient && <div className="space-y-3 rounded-md border p-3">
          <div className="space-y-1.5"><label className="text-xs font-medium" htmlFor="mcp-client-id">Client ID</label><Input autoComplete="off" id="mcp-client-id" onChange={(event) => setClientId(event.target.value)} value={clientId} /></div>
          <div className="space-y-1.5"><label className="text-xs font-medium" htmlFor="mcp-client-secret">Client secret <span className="font-normal text-muted-foreground">(if required)</span></label><Input autoComplete="off" id="mcp-client-secret" onChange={(event) => setClientSecret(event.target.value)} type="password" value={clientSecret} /></div>
          <p className="break-all text-[11px] text-muted-foreground">Callback URL: <span className="font-mono text-foreground">{readiness.data.callbackUrl}</span></p>
        </div>}
        {start.isError && <p className="text-xs text-destructive" role="alert">{start.error instanceof Error ? start.error.message : 'Unable to start authorization.'}</p>}
      </div>

      <DialogFooter>
        <Button onClick={() => onOpenChange(false)} variant="outline">Cancel</Button>
        <Button disabled={!ready || start.isPending} onClick={() => start.mutate()}>{start.isPending ? 'Connecting…' : method === 'oauth' ? `Continue to ${readiness.data?.providerHost ?? 'provider'}` : 'Verify and connect'}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>;
}
