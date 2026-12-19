import { useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { provisionWorker, revokeWorker, workerConnectionInfo } from '@/api/client';
import type { Workspace } from '@/api/types';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';

export function RunnerConnectionDialog({ onOpenChange, open, workspace }: {
  onOpenChange: (open: boolean) => void;
  open: boolean;
  workspace: Workspace | null;
}) {
  const queryClient = useQueryClient();
  const [pairingCode, setPairingCode] = useState('');
  const connection = useQuery({
    queryKey: ['worker-connection-info', workspace?.id],
    queryFn: () => workerConnectionInfo(workspace!.id),
    enabled: open && !!workspace && (!workspace.worker || workspace.worker.status === 'revoked'),
  });
  const pair = useMutation({
    mutationFn: () => provisionWorker(workspace!.id, pairingCode.trim()),
    onSuccess: () => {
      setPairingCode('');
      queryClient.invalidateQueries({ queryKey: ['workspaces'] });
    },
  });
  const revoke = useMutation({
    mutationFn: () => revokeWorker(workspace!.id),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['workspaces'] }); onOpenChange(false); },
  });
  const canPair = !workspace?.worker || workspace.worker.status === 'revoked';
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) { pair.reset(); setPairingCode(''); } onOpenChange(next); }}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>Connect runner</DialogTitle>
          <DialogDescription>Pair a Squadron worker with {workspace?.name}.</DialogDescription>
        </DialogHeader>
        {canPair ? (
          <div className="space-y-5 text-sm">
            <div className="space-y-2">
              <p className="font-medium">1. Start Squadron in your project</p>
              <p className="text-muted-foreground">Run <code className="rounded border bg-muted px-1.5 py-0.5">squadron engage</code>. Enter this URL when prompted:</p>
              {connection.data && <ConnectionDetail label="Worker URL" value={connection.data.commandCenterURL} />}
              {connection.isError && <p className="text-destructive">Unable to load the worker URL.</p>}
              {connection.data?.commandCenterURL.startsWith('ws://') && <p className="text-amber-700 dark:text-amber-400">Local HTTP is enabled. Use this only when both systems are on this machine.</p>}
            </div>
            {pair.isSuccess ? <div className="rounded-md border bg-muted p-4">
              <p className="font-medium">Code added</p>
              <p className="mt-1 text-muted-foreground">Return to Squadron and press Enter. This workspace will show the runner when it connects.</p>
            </div> : <form className="space-y-3" onSubmit={(event) => { event.preventDefault(); pair.mutate(); }}>
              <label className="block space-y-2">
                <span className="font-medium">2. Enter the code shown by Squadron</span>
                <Input autoComplete="off" onChange={(event) => setPairingCode(event.target.value)} placeholder="Worker pairing code" value={pairingCode} />
              </label>
              <p className="text-xs text-muted-foreground">The code expires 10 minutes after you add it. Return to Squadron and press Enter to finish connecting.</p>
              {pair.isError && <p className="text-destructive">{pair.error instanceof Error ? pair.error.message : 'Unable to pair runner.'}</p>}
              <Button disabled={pair.isPending || !pairingCode.trim()} type="submit">{pair.isPending ? 'Adding…' : 'Add pairing code'}</Button>
            </form>}
          </div>
        ) : (
          <div className="space-y-3 py-3 text-sm">
            <p className="text-muted-foreground">This runner is {workspace?.worker?.status}. Its signing key stays on the worker.</p>
            <Button disabled={revoke.isPending} onClick={() => revoke.mutate()} size="sm" type="button" variant="destructive">{revoke.isPending ? 'Revoking…' : 'Revoke runner'}</Button>
            {revoke.isError && <p className="text-destructive">Unable to revoke runner.</p>}
          </div>
        )}
        <DialogFooter showCloseButton />
      </DialogContent>
    </Dialog>
  );
}

function ConnectionDetail({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    await navigator.clipboard.writeText(value);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 2_000);
  }
  return <div className="flex min-w-0 items-center gap-2 rounded-md border bg-muted p-2">
    <code className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap text-xs">{value}</code>
    <Button aria-label={`Copy ${label}`} onClick={copy} size="icon-xs" type="button" variant="ghost">{copied ? <Check /> : <Copy />}</Button>
  </div>;
}
