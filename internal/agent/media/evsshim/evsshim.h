/* The few functions the agent calls in the 3GPP EVS codec (TS 26.443). The
 * codec's own names stay inside the shared library this is built into. */
#ifndef EVSSHIM_H
#define EVSSHIM_H

#define EVSSHIM_API __attribute__((visibility("default")))
#define EVSSHIM_MAX_BYTES 320 /* a frame of 128 kbit/s */

typedef struct evsshim_enc evsshim_enc;
typedef struct evsshim_dec evsshim_dec;

/* An encoder of 20 ms frames without DTX. fs is 16000, 32000 or 48000 Hz; brate
 * is one of 7200 to 128000 bit/s; swb allows super-wideband, which takes at
 * least 32000 Hz and 9600 bit/s. NULL on failure. */
EVSSHIM_API evsshim_enc *evsshim_enc_open(int fs, int brate, int swb);
/* A new bit rate and band, from the next frame on; 0 on success. */
EVSSHIM_API int evsshim_enc_rate(evsshim_enc *e, int brate, int swb);
/* Encodes fs/50 samples. Returns the frame's bits, or -1. out has room for
 * EVSSHIM_MAX_BYTES. */
EVSSHIM_API int evsshim_enc_frame(evsshim_enc *e, const short *pcm, unsigned char *out);
EVSSHIM_API void evsshim_enc_close(evsshim_enc *e);

/* A decoder with output at fs, 8000 to 48000 Hz. */
EVSSHIM_API evsshim_dec *evsshim_dec_open(int fs);
/* Decodes one frame of bits bits, in the order of a payload, to fs/50
 * samples. No bits: the frame is lost, or not sent in a pause. io is an
 * AMR-WB IO frame's type (9 for SID), or -1 for EVS Primary. 0 on success.
 * Frames above 24.4 kbit/s are refused: from 48 kbit/s on the codec works in
 * longer frames, and an AMR-WB SID_FIRST right after one makes it write past
 * the end of an array of its own. */
EVSSHIM_API int evsshim_dec_frame(evsshim_dec *d, const unsigned char *data, int bits, int io, short *pcm);
/* The band of the voice in the last frame decoded: 0 NB, 1 WB, 2 SWB, 3 FB, or
 * -1 before the first. */
EVSSHIM_API int evsshim_dec_band(const evsshim_dec *d);
EVSSHIM_API void evsshim_dec_close(evsshim_dec *d);

#endif
