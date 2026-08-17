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
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { CHANNEL_TYPE_AUTO, CHANNEL_TYPE_OPTIONS } from '../../constants'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformFormDataToCreatePayload,
} from '../channel-form'

const autoConfig = {
  default_candidate: 'primary',
  privacy_mode: 'zero-data-retention',
  router: {
    channel_id: 11,
    model: 'auto',
    target_protocol: 'openai-chat',
  },
  candidates: [
    {
      id: 'primary',
      channel_id: 10,
      model: 'upstream-model',
      rank: 0,
      target_protocol: 'openai-responses',
      semantic_categories: ['coding-complex'],
      zero_data_retention: true,
    },
  ],
}

function autoForm(autoConfigJSON: string) {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Coding Auto',
    type: CHANNEL_TYPE_AUTO,
    models: 'coding-auto',
    auto_config: autoConfigJSON,
  }
}

describe('Auto channel', () => {
  test('appears in the channel type list', () => {
    assert.deepEqual(
      CHANNEL_TYPE_OPTIONS.find((item) => item.value === CHANNEL_TYPE_AUTO),
      { value: CHANNEL_TYPE_AUTO, label: 'Auto' }
    )
  })

  test('requires a router and at least one selected model', () => {
    assert.equal(channelFormSchema.safeParse(autoForm('')).success, false)
    assert.equal(channelFormSchema.safeParse(autoForm('{')).success, false)
    assert.equal(
      channelFormSchema.safeParse(
        autoForm(JSON.stringify({ candidates: autoConfig.candidates }))
      ).success,
      false
    )
    assert.equal(
      channelFormSchema.safeParse(autoForm(JSON.stringify(autoConfig))).success,
      true
    )
  })

  test('stores Auto configuration without credentials or base URL', () => {
    const parsed = channelFormSchema.parse(autoForm(JSON.stringify(autoConfig)))
    const payload = transformFormDataToCreatePayload(parsed)

    assert.equal(payload.channel.key, null)
    assert.equal(payload.channel.base_url, null)
    assert.deepEqual(
      JSON.parse(payload.channel.settings || '{}').auto,
      autoConfig
    )
  })
})
