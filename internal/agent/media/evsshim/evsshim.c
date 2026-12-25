#include <setjmp.h>
#include <stdlib.h>
#include <string.h>

#include "options.h"
#include "cnst.h"
#include "prot.h"
#include "rom_com.h"
#include "g192.h"
#include "mime.h"

#include "evsshim.h"

/* The codec ends the program on an error (build.sh turns exit and abort into
 * evsshim_exit). Come back to the call of ours that was under way instead.
 * Its encoder or decoder is not to be used again. */
static __thread jmp_buf *back;

__attribute__((noreturn)) void evsshim_exit(int code);
void evsshim_exit(int code) {
    (void)code;
    if (back) longjmp(*back, 1);
    __builtin_trap();
}

__attribute__((noreturn)) void evsshim_abort(void);
void evsshim_abort(void) { evsshim_exit(1); }

#define GUARD(broken, failed)   \
    jmp_buf here;               \
    back = &here;               \
    if (setjmp(here)) {         \
        back = NULL;            \
        broken;                 \
        return failed;          \
    }

struct evsshim_enc {
    Encoder_State st;
    Indice ind[MAX_NUM_INDICES];
    int ready, broken;
};

struct evsshim_dec {
    Decoder_State st;
    int ready, broken;
};

static int mode_of(int brate) {
    switch (brate) {
    case 7200: case 8000: case 13200: case 32000: case 64000:
        return MODE1;
    case 9600: case 16400: case 24400: case 48000: case 96000: case 128000:
        return MODE2;
    }
    return 0;
}

static short band_of(int fs, int brate, int swb) {
    return swb && fs >= 32000 && brate >= 9600 ? SWB : WB;
}

evsshim_enc *evsshim_enc_open(int fs, int brate, int swb) {
    if ((fs != 16000 && fs != 32000 && fs != 48000) || !mode_of(brate)) return NULL;
    evsshim_enc *e = calloc(1, sizeof *e);
    if (!e) return NULL;
    GUARD(free(e), NULL)
    Encoder_State *st = &e->st;
    st->input_Fs = fs;
    st->total_brate = brate;
    st->codec_mode = (short)mode_of(brate);
    st->max_bwidth = band_of(fs, brate, swb);
    st->interval_SID = FIXED_SID_RATE;
    st->var_SID_rate_flag = 1;
    st->bitstreamformat = MIME;
    st->ind_list = e->ind;
    init_encoder(st);
    e->ready = 1;
    back = NULL;
    return e;
}

int evsshim_enc_rate(evsshim_enc *e, int brate, int swb) {
    if (!mode_of(brate)) return -1;
    e->st.max_bwidth = band_of(e->st.input_Fs, brate, swb);
    e->st.total_brate = brate;
    e->st.codec_mode = (short)mode_of(brate);
    return 0;
}

int evsshim_enc_frame(evsshim_enc *e, const short *pcm, unsigned char *out) {
    Word16 bits = 0;
    if (e->broken) return -1;
    GUARD(e->broken = 1, -1)
    evs_enc(&e->st, pcm, (short)(e->st.input_Fs / 50));
    memset(out, 0, EVSSHIM_MAX_BYTES);
    indices_to_serial(&e->st, out, &bits);
    reset_indices_enc(&e->st);
    back = NULL;
    return bits;
}

void evsshim_enc_close(evsshim_enc *e) {
    if (!e) return;
    /* After an error its parts may be half made: leave them. */
    if (e->ready && !e->broken) destroy_encoder(&e->st);
    free(e);
}

evsshim_dec *evsshim_dec_open(int fs) {
    if (fs != 8000 && fs != 16000 && fs != 32000 && fs != 48000) return NULL;
    evsshim_dec *d = calloc(1, sizeof *d);
    if (!d) return NULL;
    d->st.output_Fs = fs;
    d->st.bitstreamformat = VOIP_RTPDUMP;
    return d;
}

int evsshim_dec_frame(evsshim_dec *d, const unsigned char *data, int bits, int io, short *pcm) {
    Decoder_State *st = &d->st;
    float out[3 * L_FRAME48k];
    short n = (short)(st->output_Fs / 50);
    /* Not above 24.4 kbit/s: see evsshim.h. */
    if (d->broken || bits < 0 || bits > 488 || io > 9) return -1;
    GUARD(d->broken = 1, -1)
    if (!d->ready) {
        if (bits == 0) { /* nothing to go by yet */
            memset(pcm, 0, (size_t)n * sizeof *pcm);
            back = NULL;
            return 0;
        }
        st->ini_frame = 0;
        st->prev_use_partial_copy = 0;
        read_indices_from_djb(st, (unsigned char *)data, bits, io >= 0, (Word16)(io >= 0 ? io : 0), 1, 0, 0);
        init_decoder(st);
        d->ready = 1;
    }
    read_indices_from_djb(st, (unsigned char *)data, bits, io >= 0, (Word16)(io >= 0 ? io : 0), bits != 0, 0, 0);
    if (st->codec_mode == MODE1 && st->Opt_AMR_WB)
        amr_wb_dec(st, out);
    else if (st->codec_mode == MODE1 || !st->bfi)
        evs_dec(st, out, FRAMEMODE_NORMAL);
    else
        evs_dec(st, out, FRAMEMODE_MISSING);
    syn_output(out, n, pcm);
    if (st->ini_frame < MAX_FRAME_COUNTER) st->ini_frame++;
    back = NULL;
    return 0;
}

int evsshim_dec_band(const evsshim_dec *d) { return d->ready ? d->st.bwidth : -1; }

void evsshim_dec_close(evsshim_dec *d) {
    if (!d) return;
    if (d->ready && !d->broken) destroy_decoder(&d->st);
    free(d);
}
