def retry_class:
  if . == 401 or . == 403 then "authentication"
  elif . == 408 then "timeout"
  elif . == 429 then "rate_limit"
  elif type == "number" and . >= 500 then "service_unavailable"
  elif type == "number" then "other_http"
  else "unknown"
  end;

def session_ids:
  [.[] | .session_id? | strings] | unique;

{
  event_count: length,
  assistant_event_count: ([.[] | select(.type == "assistant")] | length),
  result_event: any(.[]; .type == "result"),
  result_event_count: ([.[] | select(.type == "result")] | length),
  successful_result_count: ([.[] | select(.type == "result" and .is_error != true)] | length),
  result_is_error: any(.[]; .type == "result" and .is_error == true),
  result_subtypes: ([.[] | select(.type == "result") | .subtype | strings] | unique),
  turn_count: ([.[] | select(.type == "result") | .num_turns | numbers] | max // 0),
  api_retry_count: ([.[] | select(.type == "system" and .subtype == "api_retry")] | length),
  api_retry_statuses: ([.[] | select(.type == "system" and .subtype == "api_retry") | .error_status | numbers] | unique),
  api_retry_classes: ([.[] | select(.type == "system" and .subtype == "api_retry") | .error_status | retry_class] | unique),
  session_id_count: (session_ids | length),
  same_session: ((session_ids | length) == 1)
}
