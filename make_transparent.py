import sys
from PIL import Image

def convert_to_transparent(input_path, output_path):
    img = Image.open(input_path).convert("RGB")
    pixels = img.load()
    
    out_img = Image.new("RGBA", img.size)
    out_pixels = out_img.load()
    
    # The background is a dark gradient, so we use a threshold
    threshold = 60
    
    for y in range(img.height):
        for x in range(img.width):
            r, g, b = pixels[x, y]
            # Calculate brightness for alpha channel
            lum = max(r, g, b)
            
            if lum <= threshold:
                out_pixels[x, y] = (0, 0, 0, 0)
            else:
                # Smoothly ramp alpha
                alpha = int((lum - threshold) * 255 / (255 - threshold))
                
                # Normalize colors so they stay vibrant
                out_r = min(255, int(r * 255 / max(1, lum)))
                out_g = min(255, int(g * 255 / max(1, lum)))
                out_b = min(255, int(b * 255 / max(1, lum)))
                
                out_pixels[x, y] = (out_r, out_g, out_b, alpha)
                
    out_img.save(output_path, "PNG")

if __name__ == "__main__":
    convert_to_transparent(sys.argv[1], sys.argv[2])
