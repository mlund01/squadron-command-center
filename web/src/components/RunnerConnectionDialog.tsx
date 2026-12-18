import { useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { revokeWorker } from '@/api/client';
import type { WorkerEnrollment } from '@/api/client';
import type { Workspace } from '@/api/types';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';

export function RunnerConnectionDialog({ freshConnection, onOpenChange, open, workspace }: {
  freshConnection?: WorkerEnrollment | null;
  onOpenChange: (open: boolean) => void;
  open: boolean;
  workspace: Workspace | null;
}) {
  const queryClient = useQueryClient();
  const revoke = useMutation({
    mutationFn: () => revokeWorker(workspace!.id),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['workspaces'] }); onOpenChange(false); },
  });
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>Worker connection</DialogTitle>
          <DialogDescription>{workspace?.name} connects to Command Center with a worker-held signing key.</DialogDescription>
        </DialogHeader>
        {freshConnection ? (
          <div className="space-y-3 text-sm">
            <p>Use this enrollment code within 10 minutes. It is shown only now.</p>
            {freshConnection.enrollmentBundle ? (
              <div className="rounded-md border bg-muted p-4">
                <p className="mb-3 text-muted-foreground">This local setup includes the one-time code and the server certificate. It does not change your machine’s trust settings.</p>
                <LocalSetupButton value={freshConnection.enrollmentBundle} />
              </div>
            ) : (
              <div className="space-y-3 rounded-md border bg-muted p-4">
                <ConnectionDetail label="Command Center secure WebSocket URL" value={freshConnection.commandCenterURL} />
                <ConnectionDetail label="One-time enrollment code" value={freshConnection.enrollmentSecret} />
              </div>
            )}
            <p className="text-muted-foreground">Run <code className="rounded border bg-muted px-1.5 py-0.5">squadron engage</code> in the workspace and {freshConnection.enrollmentBundle ? 'paste the copied setup' : 'enter these values'}. Squadron saves its private key locally.</p>
          </div>
        ) : (
          <div className="space-y-3 py-3 text-sm">
            <p className="text-muted-foreground">This worker is {workspace?.worker?.status ?? 'not enrolled'}. Its private key stays on the worker and the enrollment code cannot be retrieved.</p>
            {workspace?.worker && workspace.worker.status !== 'revoked' && <Button disabled={revoke.isPending} onClick={() => revoke.mutate()} size="sm" type="button" variant="destructive">{revoke.isPending ? 'Revoking…' : 'Revoke worker'}</Button>}
            {revoke.isError && <p className="text-destructive">Unable to revoke worker.</p>}
          </div>
        )}
        <DialogFooter showCloseButton />
      </DialogContent>
    </Dialog>
  );
}

function LocalSetupButton({ value }: { value: string }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    await navigator.clipboard.writeText(value);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 2_000);
  }
  return <Button onClick={copy} size="sm" type="button" variant="outline">{copied ? <Check /> : <Copy />}{copied ? 'Copied' : 'Copy local setup'}</Button>;
}

function ConnectionDetail({ label, value }: { label: string; value: string }) {
  return <div>
    <p className="text-xs text-muted-foreground">{label}</p>
    <div className="mt-1 flex min-w-0 items-center gap-2">
      <code className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap text-xs text-foreground">{value}</code>
      <CopyButton label={label} value={value} />
    </div>
  </div>;
}

function CopyButton({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false);
  async function copyValue() {
    await navigator.clipboard.writeText(value);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 2_000);
  }
  return <Button aria-label={`Copy ${label}`} onClick={copyValue} size="icon-xs" title={copied ? 'Copied' : `Copy ${label}`} type="button" variant="ghost">{copied ? <Check /> : <Copy />}</Button>;
}
