import React, { useEffect, useState } from 'react';
import { Button, Dialog, Input, Textarea } from '@tokeny/ui';
import { AlertTriangle, Users } from 'lucide-react';
import { useEscapeLayer } from '../../shared/escapeStack';

export interface TeamPromptDialogProps {
  open: boolean;
  title: string;
  description?: string;
  label?: string;
  placeholder?: string;
  initialValue?: string;
  confirmLabel?: string;
  maxLength?: number;
  busy?: boolean;
  onCancel: () => void;
  onConfirm: (value: string) => void | Promise<void>;
}

export const TeamPromptDialog: React.FC<TeamPromptDialogProps> = ({
  open,
  title,
  description,
  label,
  placeholder,
  initialValue = '',
  confirmLabel = '确认',
  maxLength = 80,
  busy = false,
  onCancel,
  onConfirm,
}) => {
  const [val, setVal] = useState(initialValue);
  useEscapeLayer(open, onCancel, 62);

  useEffect(() => {
    if (open) setVal(initialValue);
  }, [open, initialValue]);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const clean = val.trim();
    if (!clean || busy) return;
    void onConfirm(clean);
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onCancel();
      }}
      title={title}
      description={description}
      size="sm"
      footer={
        <>
          <Button variant="secondary" size="sm" onClick={onCancel}>
            取消
          </Button>
          <Button
            variant="primary"
            size="sm"
            loading={busy}
            disabled={!val.trim()}
            data-testid="team-prompt-confirm"
            onClick={() => {
              const clean = val.trim();
              if (clean && !busy) void onConfirm(clean);
            }}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      <form onSubmit={handleSubmit} data-testid="team-prompt-dialog">
        <Input
          label={label}
          autoFocus
          required
          maxLength={maxLength}
          data-testid="team-prompt-input"
          value={val}
          onChange={(e) => setVal(e.target.value)}
          placeholder={placeholder}
        />
      </form>
    </Dialog>
  );
};

export interface TeamConfirmDialogProps {
  open: boolean;
  title: string;
  message: string;
  confirmLabel?: string;
  danger?: boolean;
  busy?: boolean;
  onCancel: () => void;
  onConfirm: () => void | Promise<void>;
}

export const TeamConfirmDialog: React.FC<TeamConfirmDialogProps> = ({
  open,
  title,
  message,
  confirmLabel = '确认执行',
  danger = false,
  busy = false,
  onCancel,
  onConfirm,
}) => {
  useEscapeLayer(open, onCancel, 64);

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onCancel();
      }}
      title={title}
      size="sm"
      footer={
        <>
          <Button variant="secondary" size="sm" onClick={onCancel}>
            取消
          </Button>
          <Button
            variant={danger ? 'danger' : 'primary'}
            size="sm"
            loading={busy}
            data-testid="team-confirm-submit"
            onClick={() => void onConfirm()}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      <div data-testid="team-confirm-dialog" className="flex items-start gap-3">
        <span
          className={`mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl ${
            danger
              ? 'bg-danger/10 text-danger'
              : 'bg-warning/15 text-warning'
          }`}
        >
          <AlertTriangle className="h-4.5 w-4.5" />
        </span>
        <p className="text-xs leading-relaxed text-fg-secondary">{message}</p>
      </div>
    </Dialog>
  );
};

export interface CreateTeamSpaceModalProps {
  open: boolean;
  onClose: () => void;
  onSubmit: (name: string, description: string) => Promise<boolean>;
}

export const CreateTeamSpaceModal: React.FC<CreateTeamSpaceModalProps> = ({
  open,
  onClose,
  onSubmit,
}) => {
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [submitting, setSubmitting] = useState(false);

  useEscapeLayer(open, onClose, 60);

  useEffect(() => {
    if (open) {
      setName('');
      setDescription('');
      setSubmitting(false);
    }
  }, [open]);

  const handleSubmit = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (!name.trim() || submitting) return;
    setSubmitting(true);
    try {
      const ok = await onSubmit(name.trim(), description.trim());
      if (ok) onClose();
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      title={
        <span className="inline-flex items-center gap-2">
          <span className="inline-flex h-7 w-7 items-center justify-center rounded-lg bg-success/15 text-success">
            <Users className="h-4 w-4" />
          </span>
          <span>新建团队空间</span>
        </span>
      }
      description="邀请成员共享项目组合、项目分组与甘特图实时协同"
      size="sm"
      footer={
        <>
          <Button variant="secondary" size="sm" onClick={onClose}>
            取消
          </Button>
          <Button
            variant="primary"
            size="sm"
            loading={submitting}
            disabled={!name.trim()}
            data-testid="create-team-submit"
            onClick={() => void handleSubmit()}
          >
            创建团队空间
          </Button>
        </>
      }
    >
      <form
        onSubmit={(e) => void handleSubmit(e)}
        data-testid="create-team-modal"
        className="space-y-4"
      >
        <Input
          label="团队空间名称 *"
          autoFocus
          required
          maxLength={80}
          data-testid="create-team-name-input"
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="例如：交付一部、核心研发团队、客户成功协同组"
        />
        <Textarea
          label="团队简介（可选）"
          rows={2}
          maxLength={500}
          data-testid="create-team-desc-input"
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder="简要说明团队职责或项目交付范围..."
        />
      </form>
    </Dialog>
  );
};
