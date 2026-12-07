pub mod sdr;
pub mod tonemap;

use crate::model::color::ColorInfo;
use crate::model::error::MilkError;
use crate::model::frame::{RawFrame, RgbaImage};

use sdr::swizzle_sdr;
use tonemap::ToneMapper;

/// Validates that source and destination buffers have sufficient stride and byte length.
pub(crate) fn validate_frame_buffers(raw: &RawFrame<'_>, dst: &RgbaImage) -> Result<(), MilkError> {
    let width = raw.width as usize;
    let height = raw.height as usize;
    let row_bytes = width
        .checked_mul(4)
        .ok_or_else(|| MilkError::CaptureFailed("Frame row byte size overflow".to_string()))?;

    let src_stride = raw.stride as usize;
    if src_stride < row_bytes {
        return Err(MilkError::CaptureFailed(format!(
            "Source stride {src_stride} smaller than row bytes {row_bytes}"
        )));
    }
    if height > 0 {
        let min_src_len = (height - 1)
            .checked_mul(src_stride)
            .and_then(|n| n.checked_add(row_bytes))
            .ok_or_else(|| MilkError::CaptureFailed("Source buffer size overflow".to_string()))?;
        if raw.data.len() < min_src_len {
            return Err(MilkError::CaptureFailed(format!(
                "Source buffer too small: got {}, expected at least {min_src_len}",
                raw.data.len()
            )));
        }
    }

    let dst_stride = dst.row_bytes();
    let min_dst_len = height
        .checked_mul(dst_stride)
        .ok_or_else(|| MilkError::CaptureFailed("Destination buffer size overflow".to_string()))?;
    if dst.data.len() < min_dst_len {
        return Err(MilkError::CaptureFailed(format!(
            "Destination buffer too small: got {}, expected at least {min_dst_len}",
            dst.data.len()
        )));
    }

    Ok(())
}

/// Functional pipeline transform: `RawFrame` -> `RgbaImage`
/// Strictly follows grim hdr-tonemap.patch:
/// Only apply ST.2084 PQ tonemapping if `color.needs_tonemap()` is true!
/// Otherwise, use fast SDR swizzle (scaling 10-bit SDR to 8-bit SDR).
pub fn process_raw_frame(raw: &RawFrame<'_>, color: &ColorInfo) -> Result<RgbaImage, MilkError> {
    let mut image = RgbaImage::new(raw.width, raw.height);

    if color.needs_tonemap() && raw.format.is_10bit() {
        let tone_mapper = ToneMapper::new(color);
        tone_mapper.apply(raw, &mut image)?;
    } else {
        swizzle_sdr(raw, &mut image)?;
    }

    Ok(image)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::pixel::PixelFormat;

    #[test]
    fn test_swizzle_sdr_xrgb8888() {
        // B, G, R, X -> R, G, B, 255
        let data = [10u8, 20, 30, 0, 40, 50, 60, 0];
        let raw = RawFrame {
            data: &data,
            width: 2,
            height: 1,
            stride: 8,
            format: PixelFormat::Xrgb8888,
            y_invert: false,
        };
        let img = process_raw_frame(&raw, &ColorInfo::default()).unwrap();
        assert_eq!(img.data, vec![30, 20, 10, 255, 60, 50, 40, 255]);
    }

    #[test]
    fn test_rejects_short_buffer_without_panic() {
        let data = [0u8; 4];
        let raw = RawFrame {
            data: &data,
            width: 2,
            height: 2,
            stride: 8,
            format: PixelFormat::Xrgb8888,
            y_invert: false,
        };
        assert!(process_raw_frame(&raw, &ColorInfo::default()).is_err());
    }
}
