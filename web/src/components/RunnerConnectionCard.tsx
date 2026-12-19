import { useState } from 'react';
import type { FormEvent } from 'react';
import { Check, Copy, Server } from 'lucide-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { provisionWorker, revokeWorker, workerConnectionInfo } from '@/api/client';
import type { Workspace } from '@/api/types';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { cn } from '@/lib/utils';

export function RunnerConnectionCard({ workspace }: { workspace: Workspace }) {
  const queryClient = useQueryClient();
  const [pairingCode, setPairingCode] = useState('');
  const [copied, setCopied] = useState(false);
  const needsRunner = !workspace.worker || workspace.worker.status === 'revoked';
  const connection = useQuery({
    queryKey: ['worker-connection-info', workspace.id],
    queryFn: () => workerConnectionInfo(workspace.id),
    enabled: needsRunner,
  });
  const pair = useMutation({
    mutationFn: () => provisionWorker(workspace.id, pairingCode.trim()),
    onSuccess: () => {
      setPairingCode('');
      queryClient.invalidateQueries({ queryKey: ['workspaces'] });
    },
  });
  const revoke = useMutation({
    mutationFn: () => revokeWorker(workspace.id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['workspaces'] }),
  });

  async function copyURL() {
    if (!connection.data) return;
    await navigator.clipboard.writeText(connection.data.commandCenterURL);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 2_000);
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pairingCode.trim()) pair.mutate();
  }

  const status = needsRunner ? 'Not connected' : workspace.worker!.status === 'pending' ? 'Connecting' : workspace.worker!.status;
  return <Card className="lg:col-span-2" id="runner-connection">
    <CardHeader>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <div className="flex items-center gap-2.5"><Server className="size-4 text-muted-foreground" /><CardTitle>Runner</CardTitle></div>
          <CardDescription className="mt-2">The Squadron worker assigned to this workspace.</CardDescription>
        </div>
        <div className="flex items-center gap-2 rounded-md border px-2.5 py-1 text-xs text-muted-foreground">
          <span className={cn('size-2 rounded-full', status === 'connected' ? 'bg-emerald-500' : status === 'Connecting' ? 'bg-amber-500' : 'bg-muted-foreground')} />
          <span className="capitalize">{status}</span>
        </div>
      </div>
    </CardHeader>
    <CardContent>
      {needsRunner ? <div className="grid gap-6 md:grid-cols-2 md:gap-10">
        <section className="space-y-3">
          <div>
            <h3 className="text-sm font-medium">Start your worker</h3>
            <p className="mt-1 text-sm text-muted-foreground">Run <code className="rounded bg-muted px-1.5 py-0.5 text-xs">squadron engage</code> in the project directory. Enter this URL when prompted.</p>
          </div>
          {connection.isLoading && <p className="text-sm text-muted-foreground">Loading connection URL…</p>}
          {connection.isError && <p className="text-sm text-destructive">Connection URL unavailable. Check the worker transport settings.</p>}
          {connection.data && <div className="flex min-w-0 items-center gap-2 rounded-md border bg-muted/40 p-2">
            <code className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap px-1 text-xs">{connection.data.commandCenterURL}</code>
            <Button aria-label="Copy worker URL" onClick={copyURL} size="icon-sm" title={copied ? 'Copied' : 'Copy worker URL'} type="button" variant="ghost">{copied ? <Check /> : <Copy />}</Button>
          </div>}
          {connection.isError && <p className="text-sm text-destructive">Unable to load the worker URL.</p>}
          {connection.data?.commandCenterURL.startsWith('ws://') && <p className="text-xs text-muted-foreground">Local connection · available only on this machine</p>}
        </section>
        <section className="space-y-3">
          <div>
            <h3 className="text-sm font-medium">Pair this workspace</h3>
            <p className="mt-1 text-sm text-muted-foreground">Squadron will show a pairing code. Enter it here, then return to the terminal to connect.</p>
          </div>
          {pair.isSuccess ? <div className="rounded-md border border-emerald-500/30 bg-emerald-500/5 px-3 py-2 text-sm" role="status">
            <p className="font-medium text-foreground">Code added</p>
            <p className="mt-0.5 text-muted-foreground">Press Enter in the worker terminal to finish connecting.</p>
          </div> : <form className="flex flex-wrap items-end gap-2" onSubmit={submit}>
            <label className="min-w-52 flex-1 space-y-1.5 text-xs font-medium" htmlFor="runner-pairing-code">
              <span>Pairing code</span>
              <Input autoComplete="off" id="runner-pairing-code" onChange={(event) => setPairingCode(event.target.value)} placeholder="Paste code from Squadron" value={pairingCode} />
            </label>
            <Button disabled={!pairingCode.trim() || pair.isPending} type="submit">{pair.isPending ? 'Adding…' : 'Pair runner'}</Button>
          </form>}
          <p className="text-xs text-muted-foreground">Codes are valid for 10 minutes after you add them.</p>
          {pair.isError && <p className="text-sm text-destructive">{pair.error instanceof Error ? pair.error.message : 'Unable to add pairing code.'}</p>}
        </section>
      </div> : <div className="flex flex-wrap items-center justify-between gap-4 text-sm">
        <div>
          <p>{workspace.worker!.status === 'connected' ? 'The runner is connected and ready.' : workspace.worker!.status === 'pending' ? 'The runner is enrolled and connecting.' : 'The runner is disconnected.'}</p>
          <p className="mt-1 text-xs text-muted-foreground">Its signing key stays on the worker.</p>
          {workspace.worker?.lastSeenAt && <p className="mt-1 text-xs text-muted-foreground">Last seen {new Date(workspace.worker.lastSeenAt).toLocaleString()}</p>}
        </div>
        <Button disabled={revoke.isPending} onClick={() => revoke.mutate()} size="sm" type="button" variant="destructive">{revoke.isPending ? 'Revoking…' : 'Revoke runner'}</Button>
        {revoke.isError && <p className="w-full text-sm text-destructive">Unable to revoke runner.</p>}
      </div>}
    </CardContent>
  </Card>;
}
