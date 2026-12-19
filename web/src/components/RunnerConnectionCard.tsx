import { useState } from 'react';
import type { FormEvent } from 'react';
import { Check, Copy } from 'lucide-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { provisionWorker, revokeWorker, workerConnectionInfo } from '@/api/client';
import type { Workspace } from '@/api/types';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { cn } from '@/lib/utils';

const unpaired = { label: 'Not connected', dot: 'bg-muted-foreground' };
const runnerStatus = {
  connected: { label: 'Connected', dot: 'bg-emerald-500' },
  disconnected: { label: 'Offline', dot: 'bg-destructive' },
  pending: { label: 'Connecting', dot: 'bg-amber-500' },
  revoked: unpaired,
};

export function RunnerConnectionCard({ workspace }: { workspace: Workspace }) {
  const queryClient = useQueryClient();
  const worker = workspace.worker?.status === 'revoked' ? undefined : workspace.worker;
  const status = worker ? runnerStatus[worker.status] : unpaired;
  const revoke = useMutation({
    mutationFn: () => revokeWorker(workspace.id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['workspaces'] }),
  });

  return (
    <Card aria-labelledby="runner-settings-title" className="gap-0 py-0 lg:col-span-2" id="runner-connection">
      <CardHeader className="flex flex-wrap items-center justify-between gap-2 px-4 py-4 sm:px-5">
        <h2 className="text-sm font-semibold" id="runner-settings-title">Runner connection</h2>
        <span className="inline-flex items-center gap-2 text-xs text-muted-foreground" role="status">
          <span aria-hidden="true" className={cn('size-1.5 rounded-full', status.dot)} />
          {status.label}
        </span>
      </CardHeader>
      <CardContent className="@container border-t px-0">
        {worker ? (
          <div className="space-y-2 px-4 py-3 sm:px-5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="text-xs text-muted-foreground">
                {worker.lastSeenAt
                  ? `Last seen ${new Date(worker.lastSeenAt).toLocaleString()}`
                  : 'Waiting for the runner to connect.'}
              </p>
              <Button className="text-destructive" disabled={revoke.isPending} onClick={() => revoke.mutate()} size="sm" type="button" variant="outline">
                {revoke.isPending ? 'Revoking…' : 'Revoke runner'}
              </Button>
            </div>
            {revoke.isError && <p className="text-xs text-destructive" role="alert">{revoke.error.message}</p>}
          </div>
        ) : (
          <RunnerPairingForm workspaceId={workspace.id} />
        )}
      </CardContent>
    </Card>
  );
}

function RunnerPairingForm({ workspaceId }: { workspaceId: string }) {
  const queryClient = useQueryClient();
  const [pairingCode, setPairingCode] = useState('');
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const connection = useQuery({
    queryKey: ['worker-connection-info', workspaceId],
    queryFn: () => workerConnectionInfo(workspaceId),
  });
  const url = connection.data?.commandCenterURL;
  const pair = useMutation({
    mutationFn: (code: string) => provisionWorker(workspaceId, code),
    onSuccess: () => {
      setPairingCode('');
      return queryClient.invalidateQueries({ queryKey: ['workspaces'] });
    },
  });

  async function copyURL() {
    if (!url) return;
    try {
      await navigator.clipboard.writeText(url);
      setCopyState('copied');
    } catch {
      setCopyState('failed');
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const code = pairingCode.trim();
    if (url && code && !pair.isPending) pair.mutate(code);
  }

  return (
    <div className="divide-y divide-border">
      <div className="grid gap-2 px-4 py-4 sm:px-5 @min-[33rem]:grid-cols-[8.5rem_minmax(0,1fr)] @min-[33rem]:gap-4">
        <h3 className="text-sm font-medium">Start the runner</h3>
        <div className="max-w-xl space-y-2">
          <p className="text-xs leading-relaxed text-muted-foreground">
            Run <code className="font-medium text-foreground">squadron engage</code> in your project directory and paste this URL when prompted.
          </p>
          {url && (
            <div className="flex min-h-9 items-center gap-2 rounded-md border bg-muted/30 pl-3 pr-1">
              <code className="min-w-0 flex-1 break-all py-2 text-xs">{url}</code>
              <Button className="min-w-[5.5rem]" onClick={copyURL} size="xs" type="button" variant="ghost">
                {copyState === 'copied' ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
                <span aria-live="polite">{copyState === 'copied' ? 'Copied' : 'Copy URL'}</span>
              </Button>
            </div>
          )}
          {connection.isPending && <p className="text-xs text-muted-foreground" role="status">Loading runner URL…</p>}
          {!connection.isPending && !url && (
            <p className="text-xs text-destructive" role="alert">{connection.error?.message ?? 'Runner URL unavailable.'}</p>
          )}
          {copyState === 'failed' && <p className="text-xs text-muted-foreground" role="status">Select the URL to copy it manually.</p>}
          {url?.startsWith('ws://') && <p className="text-xs text-muted-foreground">Local only · unencrypted</p>}
        </div>
      </div>
      {url && (
        <form className="grid gap-2 px-4 py-4 sm:px-5 @min-[33rem]:grid-cols-[8.5rem_minmax(0,1fr)] @min-[33rem]:gap-4" onSubmit={submit}>
          {pair.isSuccess ? (
            <>
              <h3 className="text-sm font-medium">Finish pairing</h3>
              <div className="max-w-xl space-y-2">
                <p className="text-xs leading-relaxed" role="status">
                  <Check aria-hidden="true" className="mr-1 inline size-3.5 text-emerald-600" />
                  Code saved. Press Enter in the Squadron terminal within 10 minutes.
                </p>
                <Button onClick={() => pair.reset()} size="xs" type="button" variant="outline">Use another code</Button>
              </div>
            </>
          ) : (
            <>
              <label className="text-sm font-medium @min-[33rem]:pt-2" htmlFor="runner-pairing-code">Pairing code</label>
              <div className="max-w-xl space-y-2">
                <div className="flex flex-wrap items-start gap-2">
                  <Input
                    aria-describedby={pair.isError ? 'runner-pairing-error' : undefined}
                    aria-invalid={pair.isError}
                    autoComplete="off"
                    className="min-w-40 flex-1"
                    disabled={pair.isPending}
                    id="runner-pairing-code"
                    onChange={(event) => {
                      setPairingCode(event.target.value);
                      if (pair.isError) pair.reset();
                    }}
                    placeholder="Code from terminal"
                    spellCheck={false}
                    value={pairingCode}
                  />
                  <Button disabled={!pairingCode.trim() || pair.isPending} type="submit">
                    {pair.isPending ? 'Saving…' : 'Pair runner'}
                  </Button>
                </div>
                {pair.isError && <p className="text-xs text-destructive" id="runner-pairing-error" role="alert">{pair.error.message}</p>}
              </div>
            </>
          )}
        </form>
      )}
    </div>
  );
}
