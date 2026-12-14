// Package usage records LLM calls, folds older usage, and serves token, spend,
// and account-router usage reports.
//
// Usage is read from what each source already records and kept in llm_usage.
// Tokens are saved once and never inferred on a read. A row's uid is the
// provider's reply ID, so reading anything twice adds nothing. Each position
// moves in the same transaction as its rows, so a restart loses and repeats
// nothing. Older calls are folded into daily rows, and a call older than the
// newest folded day is not stored again.
//
// Reports and rollups use the configured calendar. Spend is estimated from public list prices,
// not the bill. The account router keeps existing chats on their accounts;
// it assigns new chats to the lowest-priority number with usage left.
package usage
