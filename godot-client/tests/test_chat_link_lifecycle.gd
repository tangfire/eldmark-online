extends TestCase
## M6-2B.1 §2.2 — the close classification of ChatLink: ONLY the
## single-device notice marks an explicit revocation. A plain network
## drop must recover even within the first seconds of the connection —
## the M6-2B baseline misread any close inside8s as a kick and refused
## to reconnect (recorded here as the behavior this test forbids).

const KICK_CODE := 101 # template notificationCodeSingleDevice (session_events.go)


func test_kick_code_matches_the_template() -> void:
	# If the template's notification code drifts, every kick would be
	# misclassified as a transient fault (and the old device would fight
	# back for a war of reconnects).
	assert_eq(ChatLink.KICK_NOTIFICATION_CODE, KICK_CODE,
			"single-device notification code")


func test_notice_then_close_is_an_explicit_revocation() -> void:
	var now := 100000
	var notice := now - 500 # the template delays the disconnect so the
	# notice lands first: a close right after it is the new device's.
	assert_true(ChatLink.is_revocation(notice, now),
			"a close within the window after the notice is a revocation")
	assert_false(ChatLink.is_revocation(notice, now + ChatLink.KICK_NOTICE_WINDOW_MS),
			"outside the window it is not")


func test_plain_close_never_counts_as_revocation() -> void:
	# The M6-2B bug: a close WITHIN seconds of connecting was treated
	# as a kick and blocked reconnection. Without a notice — however
	# fast the close comes — it is a transient fault and must recover.
	var connected := 100000
	for since_connect in [0, 1, 2, 4, 7, 9, 30]:
		assert_false(ChatLink.is_revocation(-1000000000, connected + since_connect),
				"a plain close at +%ds is not a revocation" % since_connect)
	# A stale notice from minutes ago must notclassify a fresh close.
	assert_false(ChatLink.is_revocation(connected - 600000, connected + 5),
			"an old notice does not classify a fresh close")
