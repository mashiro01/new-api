/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'
import { Combobox } from '@/components/ui/combobox'
import { Label } from '@/components/ui/label'

import { getChannels } from '../api'
import { CHANNEL_TYPE_AUTO } from '../constants'
import type { AutoChannelCandidate, AutoChannelConfig, Channel } from '../types'

function targetKey(channelID: number, model: string): string {
  return `${channelID}:${encodeURIComponent(model)}`
}

function parseConfig(value: string): AutoChannelConfig | undefined {
  try {
    const parsed = JSON.parse(value) as AutoChannelConfig
    return parsed && Array.isArray(parsed.candidates) ? parsed : undefined
  } catch {
    return undefined
  }
}

function targetProtocol(
  channelType: number
): AutoChannelCandidate['target_protocol'] {
  if (channelType === 14) return 'anthropic-messages'
  if (channelType === 57) return 'openai-responses'
  return 'openai-chat'
}

function candidateID(
  model: string,
  channelID: number,
  used: Set<string>
): string {
  const base =
    model.replaceAll(/[^a-zA-Z0-9._-]/g, '-').slice(0, 64) ||
    `channel-${channelID}`
  if (!used.has(base)) return base
  return `${base.slice(0, 54)}-${channelID}`
}

interface AutoChannelSelectorProps {
  value: string
  onChange: (value: string) => void
  currentChannelID?: number
}

export function AutoChannelSelector({
  value,
  onChange,
  currentChannelID,
}: AutoChannelSelectorProps) {
  const { t } = useTranslation()
  const { data, isPending } = useQuery({
    queryKey: ['channels', 'auto-targets'],
    queryFn: () => getChannels({ p: 0, page_size: 1000, status: 'enabled' }),
  })
  const config = useMemo(() => parseConfig(value), [value])
  const channels = useMemo(
    () =>
      (data?.data?.items ?? []).filter(
        (channel) =>
          channel.type !== CHANNEL_TYPE_AUTO && channel.id !== currentChannelID
      ),
    [currentChannelID, data]
  )
  const targets = useMemo(
    () =>
      channels.flatMap((channel) =>
        channel.models
          .split(',')
          .map((model) => model.trim())
          .filter(Boolean)
          .map((model) => ({
            channel,
            model,
            value: targetKey(channel.id, model),
            label: `${channel.name} / ${model}`,
          }))
      ),
    [channels]
  )
  const targetByKey = useMemo(
    () => new Map(targets.map((target) => [target.value, target])),
    [targets]
  )
  const routerValue = config?.router
    ? targetKey(config.router.channel_id, config.router.model)
    : ''
  const selectedCandidates = (config?.candidates ?? []).map((candidate) =>
    targetKey(candidate.channel_id, candidate.model)
  )

  const updateConfig = (routerKey: string, candidateKeys: string[]): void => {
    const router = targetByKey.get(routerKey)
    const selected = candidateKeys
      .map((key) => targetByKey.get(key))
      .filter(
        (
          target
        ): target is {
          channel: Channel
          model: string
          value: string
          label: string
        } => Boolean(target)
      )
    const existing = new Map(
      (config?.candidates ?? []).map((candidate) => [
        targetKey(candidate.channel_id, candidate.model),
        candidate,
      ])
    )
    const usedIDs = new Set<string>()
    const candidates = selected.map((target, rank) => {
      const prior = existing.get(target.value)
      const id =
        prior?.id || candidateID(target.model, target.channel.id, usedIDs)
      usedIDs.add(id)
      return {
        id,
        channel_id: target.channel.id,
        model: target.model,
        target_protocol: targetProtocol(target.channel.type),
        zero_data_retention: true,
        ...prior,
        rank,
      } satisfies AutoChannelCandidate
    })

    onChange(
      JSON.stringify({
        ...config,
        default_candidate: candidates[0]?.id ?? '',
        privacy_mode: config?.privacy_mode ?? 'zero-data-retention',
        router: router
          ? {
              channel_id: router.channel.id,
              model: router.model,
              target_protocol: 'openai-chat',
            }
          : undefined,
        candidates,
      } satisfies AutoChannelConfig)
    )
  }

  return (
    <div className='space-y-4'>
      <div className='space-y-2'>
        <Label>{t('Semantic Router channel')}</Label>
        <Combobox
          options={targets}
          value={routerValue}
          onValueChange={(next) => updateConfig(next ?? '', selectedCandidates)}
          placeholder={t('Select the Semantic Router channel')}
          emptyText={t('No enabled channels')}
          openOnFocus
        />
      </div>
      <div className='space-y-2'>
        <Label>{t('Models used by Auto')}</Label>
        <MultiSelect
          options={targets.filter((target) => target.value !== routerValue)}
          selected={selectedCandidates}
          onChange={(next) => updateConfig(routerValue, next)}
          placeholder={
            isPending ? t('Loading channels...') : t('Select models for Auto')
          }
          emptyText={t('No enabled channels')}
          disabled={isPending}
        />
      </div>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Auto uses the standard channel test and manages routing capability, health, and latency in the background.'
        )}
      </p>
    </div>
  )
}
